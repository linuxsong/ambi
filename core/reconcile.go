package core

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
)

var errDuplicateGlobalKey = errors.New("core: duplicate GlobalKey within the same frame")

type phase1State struct {
	tree           *treeStore
	activeNodes    map[NodeID]struct{}
	seenGlobalKeys map[GlobalKey]NodeID
	detachedRoots  []*RenderNode
	pendingMount   []*RenderNode
	pendingUnmount []*RenderNode
}

func newPhase1State(t *treeStore) *phase1State {
	return &phase1State{
		tree:           t,
		activeNodes:    make(map[NodeID]struct{}),
		seenGlobalKeys: make(map[GlobalKey]NodeID),
	}
}

func (st *phase1State) claimExistingNode(n *RenderNode) {
	if gk := n.globalKey(); gk.Valid() {
		if prevID, dup := st.seenGlobalKeys[gk]; dup && prevID != n.id {
			panic(errDuplicateGlobalKey)
		}
		st.seenGlobalKeys[gk] = n.id
	}
	st.activeNodes[n.id] = struct{}{}
}

func (st *phase1State) queueSubtreeDetach(n *RenderNode) {
	if n == nil {
		return
	}
	st.detachedRoots = append(st.detachedRoots, n)
}

type envScopeSpec struct {
	keyID uint32
	val   any
	equal func(a, b any) bool
}

type elemMeta struct {
	key        string
	hasKey     bool
	globalKey  GlobalKey
	explicitID string
	scopeIDs   []string
	theme      *Theme
	envScopes  []envScopeSpec
}

type reconcileContext struct {
	cx             *Cx
	parent         *RenderNode
	candidates     []*RenderNode
	used           []bool
	slotIndex      int32
	childIndex     int
	flowPath       uint64
	flowDepth      int
	inEachRow      bool
	eachRowKey     string
	parentMigrated bool
	meta           elemMeta
}

func (rc reconcileContext) withFlowDepth() reconcileContext {
	if rc.flowDepth >= maxFlowDepth {
		panic(errMaxFlowDepthExceeded)
	}
	rc.flowDepth++
	return rc
}

func mergeElemMeta(outer elemMeta, key string, hasKey bool, gk GlobalKey, id, scopeID string) elemMeta {
	if !outer.hasKey && hasKey {
		outer.key = key
		outer.hasKey = true
	}
	if !outer.globalKey.Valid() && gk.Valid() {
		outer.globalKey = gk
	}
	if outer.explicitID == "" && id != "" {
		outer.explicitID = id
	}
	if scopeID != "" {
		outer.scopeIDs = append(slices.Clone(outer.scopeIDs), scopeID)
	}
	return outer
}

func childCxForNode(parentCx *Cx, n *RenderNode) *Cx {
	if n == nil || n.cold == nil {
		return parentCx
	}
	c := n.cold
	hasEnv := len(c.envScopes) > 0
	hasTheme := c.theme != nil && c.theme.override != nil
	if !hasEnv && !hasTheme {
		return parentCx
	}
	cp := *parentCx
	if hasEnv {
		// Re-link the outermost node scope whenever an ancestor environment may have changed.
		c.envScopes[0].scope.parent = parentCx.env
		cp.env = c.envScopes[len(c.envScopes)-1].scope
	}
	if hasTheme {
		cp.theme = c.theme.override
		cp.themeDep = c.theme.dep
	}
	return &cp
}

// runRoot executes Phase 1 reconciliation using the 3-way rootSub dispatch:
//  1. oldRoot == nil || forceRun || rootSub.needsRun: record rootSub and run rootEl.
//  2. oldRoot.dirty&(dirtyReconcile|subDirtyReconcile) != 0: clear readTarget and walk dirty subtrees.
//  3. Otherwise: mark oldRoot active without re-running Build.
func (t *treeStore) runRoot(rootEl Element, forceRun bool) {
	if t == nil {
		return
	}
	baseCx := t.baseCx()
	st := newPhase1State(t)
	t.nodeErrors = t.nodeErrors[:0]

	t.app.withPhase(phaseBuild, func() {
		oldRoot := t.rootNode()
		if oldRoot == nil || forceRun || t.rootSub.needsRun(t.app) {
			t.runRootRebuild(st, baseCx, oldRoot, rootEl)
			return
		}
		if oldRoot.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			skipCx := *baseCx
			skipCx.readTarget = nil
			t.reconcileExistingNode(st, oldRoot, &skipCx)
			return
		}
		t.markExistingActive(st, oldRoot)
	})

	t.finalizeDetached(st)
	commitReconcileLifecycle(t, st, baseCx)
	t.ids.rebuild(t.rootNode(), t.allowDuplicateIDs)
	if len(t.ids.duplicateErrors) > 0 {
		t.nodeErrors = append(t.nodeErrors, t.ids.duplicateErrors...)
	}
}

func (t *treeStore) runRootRebuild(st *phase1State, baseCx *Cx, oldRoot *RenderNode, rootEl Element) {
	rec := t.rootSub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			t.rootSub.abortRecord()
		}
	}()
	rootCx := *baseCx
	rootCx.readTarget = rec
	var cands []*RenderNode
	var used []bool
	if oldRoot != nil {
		cands = []*RenderNode{oldRoot}
		used = make([]bool, 1)
	}
	rootRC := reconcileContext{
		cx:         &rootCx,
		candidates: cands,
		used:       used,
	}
	newRoot := t.reconcileSingleRoot(st, rootEl, rootRC)
	if oldRoot != nil && oldRoot != newRoot {
		st.queueSubtreeDetach(oldRoot)
	}
	if newRoot != nil {
		newRoot.parentPtr = nil
		t.root = newRoot.id
	} else {
		t.root = 0
	}
	t.rootSub.commitRecord()
	committed = true
}

func (t *treeStore) finalizeDetached(st *phase1State) {
	if len(st.detachedRoots) == 0 {
		return
	}
	visited := make(map[NodeID]struct{}, len(st.detachedRoots))
	var prune func(u *RenderNode)
	prune = func(u *RenderNode) {
		if u == nil {
			return
		}
		if _, active := st.activeNodes[u.id]; active {
			return
		}
		if _, seen := visited[u.id]; seen {
			return
		}
		visited[u.id] = struct{}{}
		hasLiveChild := false
		for i := len(u.children) - 1; i >= 0; i-- {
			ch := u.children[i]
			if ch == nil {
				continue
			}
			if _, active := st.activeNodes[ch.id]; active {
				u.children[i] = nil
				hasLiveChild = true
				continue
			}
			prune(ch)
		}
		if hasLiveChild {
			clear(u.children)
			u.children = u.children[:0]
		}
		if u.cold != nil && u.cold.globalKey.Valid() && t.globalKeys[u.cold.globalKey] == u.id {
			delete(t.globalKeys, u.cold.globalKey)
		}
		st.pendingUnmount = append(st.pendingUnmount, u)
	}
	for _, root := range st.detachedRoots {
		prune(root)
	}
	st.detachedRoots = st.detachedRoots[:0]
}

func (t *treeStore) markExistingActive(st *phase1State, n *RenderNode) {
	if n == nil {
		return
	}
	st.claimExistingNode(n)
	for _, ch := range n.children {
		if ch == nil {
			continue
		}
		if ch.parentPtr != n {
			panic(errDuplicateGlobalKey)
		}
		t.markExistingActive(st, ch)
	}
}

func (t *treeStore) reconcileExistingNode(st *phase1State, n *RenderNode, parentCx *Cx) {
	if n == nil {
		return
	}
	st.claimExistingNode(n)
	childCx := childCxForNode(parentCx, n)
	if n.kind == kindComponent || n.kind == kindFunc {
		subNeeds := n.cold != nil && n.cold.buildSub != nil && n.cold.buildSub.needsRun(t.app)
		if n.dirty&dirtyReconcile != 0 || subNeeds {
			if n.kind == kindComponent {
				t.rebuildComponentBody(st, n, childCx, false)
			} else {
				t.rebuildFuncBody(st, n, childCx, false)
			}
			return
		}
	}
	if n.dirty&subDirtyReconcile != 0 {
		t.reconcileExistingSubtree(st, n, childCx)
		n.dirty &^= dirtyReconcile | subDirtyReconcile
		return
	}
	t.markExistingActive(st, n)
}

func (t *treeStore) reconcileExistingSubtree(st *phase1State, n *RenderNode, childCx *Cx) {
	for _, ch := range n.children {
		if ch == nil {
			continue
		}
		if ch.parentPtr != n {
			panic(errDuplicateGlobalKey)
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			t.reconcileExistingNode(st, ch, childCx)
			continue
		}
		t.markExistingActive(st, ch)
	}
}

func isMultiElementRoot(el Element) bool {
	cur := el
	for depth := 0; ; depth++ {
		if isEmptyElement(cur) {
			return false
		}
		if next, ok := unwrapFlowStep(cur); ok {
			if depth >= maxFlowDepth {
				panic(errMaxFlowDepthExceeded)
			}
			cur = next
			continue
		}
		switch cur.(type) {
		case *fragmentElement, eachReconcileTarget:
			return true
		default:
			return false
		}
	}
}

func (t *treeStore) reconcileSingleRoot(st *phase1State, el Element, rc reconcileContext) *RenderNode {
	for {
		if isEmptyElement(el) {
			return nil
		}
		switch v := el.(type) {
		case *branchSlot:
			rc = rc.withFlowDepth()
			rc.flowPath = mixFlowBranch(rc.flowPath, v.thenBranch)
			el = v.child
		case *singleSlotGuard:
			rc = rc.withFlowDepth()
			el = v.child
		case *identityElement:
			rc = t.applyIdentityWrapper(v, rc, true)
			el = v.child
		case *themeScopeElement:
			rc = rc.withFlowDepth()
			if v.theme != nil {
				rc.meta.theme = v.theme
			}
			el = v.child
		case *envElement:
			rc = rc.withFlowDepth()
			rc.meta.envScopes = append(slices.Clone(rc.meta.envScopes), envScopeSpec{
				keyID: v.keyID,
				val:   v.val,
				equal: v.equal,
			})
			el = v.child
		case *fragmentElement, eachReconcileTarget:
			panic(errMultiElementInSingleSlot)
		default:
			return t.reconcileConcreteNode(st, el, rc)
		}
	}
}

func (t *treeStore) applyIdentityWrapper(v *identityElement, rc reconcileContext, singleRoot bool) reconcileContext {
	rc = rc.withFlowDepth()
	switch v.kind {
	case identityKey:
		if !singleRoot && isMultiElementRoot(v.child) {
			rc.flowPath = mixFlowKey(rc.flowPath, v.text)
			return rc
		}
		if !rc.meta.hasKey {
			rc.meta.key = v.text
			rc.meta.hasKey = true
		}
	case identityGlobalKey:
		if isMultiElementRoot(v.child) {
			panic(errMultiElementInSingleSlot)
		}
		if !rc.meta.globalKey.Valid() && v.globalKey.Valid() {
			rc.meta.globalKey = v.globalKey
		}
	case identityExplicitID:
		if isMultiElementRoot(v.child) {
			panic(errMultiElementInSingleSlot)
		}
		if rc.meta.explicitID == "" && v.text != "" {
			rc.meta.explicitID = v.text
		}
	case identityScopeID:
		if v.text != "" {
			rc.meta.scopeIDs = append(slices.Clone(rc.meta.scopeIDs), v.text)
		}
	default:
	}
	return rc
}

func (t *treeStore) reconcileContainerChildren(
	st *phase1State,
	parent *RenderNode,
	childCx *Cx,
	children []Element,
	oldChildren []*RenderNode,
	parentMigrated bool,
) []*RenderNode {
	var used []bool
	if len(oldChildren) > 0 {
		used = make([]bool, len(oldChildren))
	}
	var out []*RenderNode
	for i, child := range children {
		if isEmptyElement(child) {
			continue
		}
		childRC := reconcileContext{
			cx:             childCx,
			parent:         parent,
			candidates:     oldChildren,
			used:           used,
			slotIndex:      int32(i),
			childIndex:     len(out),
			parentMigrated: parentMigrated,
		}
		t.reconcileContainerChild(st, child, childRC, &out)
	}
	for ci, cand := range oldChildren {
		if cand == nil || used[ci] {
			continue
		}
		if _, active := st.activeNodes[cand.id]; active {
			continue
		}
		st.queueSubtreeDetach(cand)
	}
	return out
}

func (t *treeStore) reconcileContainerChild(st *phase1State, el Element, rc reconcileContext, out *[]*RenderNode) {
	if isEmptyElement(el) {
		return
	}
	switch v := el.(type) {
	case *singleSlotGuard, *themeScopeElement, *envElement:
		rc.childIndex = len(*out)
		if node := t.reconcileSingleRoot(st, el, rc); node != nil {
			*out = append(*out, node)
		}
	case *branchSlot:
		rc = rc.withFlowDepth()
		rc.flowPath = mixFlowBranch(rc.flowPath, v.thenBranch)
		t.reconcileContainerChild(st, v.child, rc, out)
	case *identityElement:
		rc = t.applyIdentityWrapper(v, rc, false)
		t.reconcileContainerChild(st, v.child, rc, out)
	case *fragmentElement:
		rc = rc.withFlowDepth()
		baseFlow := rc.flowPath
		for k, sub := range v.children {
			subRC := rc
			subRC.flowPath = mixFlowFragment(baseFlow, k)
			subRC.childIndex = len(*out)
			t.reconcileContainerChild(st, sub, subRC, out)
		}
	case eachReconcileTarget:
		t.reconcileEach(st, v, rc, out)
	default:
		rc.childIndex = len(*out)
		if node := t.reconcileConcreteNode(st, el, rc); node != nil {
			*out = append(*out, node)
		}
	}
}

func (t *treeStore) reconcileEach(st *phase1State, target eachReconcileTarget, rc reconcileContext, out *[]*RenderNode) {
	rc = rc.withFlowDepth()
	// Mix the fixed container slot index before row keys so adjacent Each blocks never collide.
	eachFlow := mixFlowFragment(rc.flowPath, int(rc.slotIndex))
	slotKey := eachSlotKey{flowPath: rc.flowPath, slotIndex: rc.slotIndex}
	pc := rc.parent.ensureCold()
	if pc.eachMap == nil {
		pc.eachMap = make(map[eachSlotKey]*eachState)
	}
	es := pc.eachMap[slotKey]
	if es == nil {
		es = &eachState{}
		pc.eachMap[slotKey] = es
	}

	count := target.eachLen(rc.cx)
	if count == 0 {
		for _, oldID := range es.rows {
			if old := t.arena.resolve(oldID); old != nil {
				st.queueSubtreeDetach(old)
			}
		}
		clear(es.rows)
		return
	}

	effectiveKeys := buildEffectiveEachKeys(target, rc.cx, count)
	nextRows := make(map[string]NodeID, count)
	for i := range count {
		ek := effectiveKeys[i]
		rowFlow := mixFlowKey(eachFlow, ek)
		rowEl := target.eachBuildAt(rc.cx, i)
		rowCands, rowUsed := lookupEachRowCandidate(t, rc.parent, es.rows, ek)
		rowRC := reconcileContext{
			cx:             rc.cx,
			parent:         rc.parent,
			candidates:     rowCands,
			used:           rowUsed,
			slotIndex:      rc.slotIndex,
			childIndex:     len(*out),
			flowPath:       rowFlow,
			flowDepth:      rc.flowDepth,
			inEachRow:      true,
			eachRowKey:     ek,
			parentMigrated: rc.parentMigrated,
		}
		if node := t.reconcileSingleRoot(st, rowEl, rowRC); node != nil {
			nextRows[ek] = node.id
			*out = append(*out, node)
		}
	}
	for ek, oldID := range es.rows {
		if nextRows[ek] == oldID {
			continue
		}
		if old := t.arena.resolve(oldID); old != nil {
			st.queueSubtreeDetach(old)
		}
	}
	es.rows = nextRows
}

func buildEffectiveEachKeys(target eachReconcileTarget, rc ReadContext, count int) []string {
	rawKeys := make([]string, count)
	literalKeys := make(map[string]struct{}, count)
	for i := range count {
		k := target.eachKeyAt(rc, i)
		rawKeys[i] = k
		literalKeys[k] = struct{}{}
	}
	out := make([]string, count)
	seen := make(map[string]struct{}, count)
	for i, raw := range rawKeys {
		if _, dup := seen[raw]; !dup {
			seen[raw] = struct{}{}
			out[i] = raw
			continue
		}
		for suffix := 2; ; suffix++ {
			cand := raw + "#dup" + strconv.Itoa(suffix)
			if _, used := seen[cand]; used {
				continue
			}
			if _, lit := literalKeys[cand]; lit {
				continue
			}
			seen[cand] = struct{}{}
			out[i] = cand
			break
		}
	}
	return out
}

func lookupEachRowCandidate(t *treeStore, parent *RenderNode, rows map[string]NodeID, ek string) ([]*RenderNode, []bool) {
	oldID, ok := rows[ek]
	if !ok {
		return nil, nil
	}
	old := t.arena.resolve(oldID)
	if old == nil || old.parentPtr != parent || old.cold == nil || !old.cold.inEachRow || old.cold.eachRowKey != ek {
		return nil, nil
	}
	return []*RenderNode{old}, make([]bool, 1)
}

func (t *treeStore) reconcileConcreteNode(st *phase1State, el Element, rc reconcileContext) *RenderNode {
	switch v := el.(type) {
	case *DivElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		return t.reconcileDiv(st, v, rc)
	case *TextElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		return t.reconcileText(st, v, rc)
	case *funcElement:
		return t.reconcileFunc(st, v, rc)
	case mountedElement:
		k, hasKey, gk, id, scopeID := v.mountedMeta()
		rc.meta = mergeElemMeta(rc.meta, k, hasKey, gk, id, scopeID)
		return t.reconcileComponent(st, v, rc)
	default:
		panic("core: unsupported Element type in reconciliation")
	}
}

func nodeMatchesSpec(cand *RenderNode, kind nodeKind, compType reflect.Type, hasProps bool) bool {
	if cand == nil || cand.kind != kind {
		return false
	}
	if kind != kindComponent {
		return true
	}
	if cand.cold == nil || cand.cold.comp == nil {
		return false
	}
	return cand.cold.compType == compType && (cand.cold.comp.propsSlot != nil) == hasProps
}

func (t *treeStore) matchCandidate(
	st *phase1State,
	rc *reconcileContext,
	kind nodeKind,
	compType reflect.Type,
	hasProps bool,
) (existing *RenderNode, migrated bool) {
	if rc.meta.globalKey.Valid() {
		if _, dup := st.seenGlobalKeys[rc.meta.globalKey]; dup {
			panic(errDuplicateGlobalKey)
		}
		if id, ok := t.globalKeys[rc.meta.globalKey]; ok {
			if cand := t.arena.resolve(id); cand != nil && nodeMatchesSpec(cand, kind, compType, hasProps) {
				markCandidateUsed(rc, cand)
				return cand, cand.parentPtr != rc.parent
			}
		}
		return nil, false
	}
	for ci, cand := range rc.candidates {
		if !t.localCandidateMatches(st, rc, ci, cand, kind, compType, hasProps) {
			continue
		}
		if ci < len(rc.used) {
			rc.used[ci] = true
		}
		return cand, false
	}
	return nil, false
}

func markCandidateUsed(rc *reconcileContext, target *RenderNode) {
	for ci, cand := range rc.candidates {
		if cand == target && ci < len(rc.used) {
			rc.used[ci] = true
			return
		}
	}
}

func (t *treeStore) localCandidateMatches(
	st *phase1State,
	rc *reconcileContext,
	ci int,
	cand *RenderNode,
	kind nodeKind,
	compType reflect.Type,
	hasProps bool,
) bool {
	if cand == nil || (ci < len(rc.used) && rc.used[ci]) {
		return false
	}
	if _, active := st.activeNodes[cand.id]; active {
		return false
	}
	if cand.parentPtr != rc.parent {
		return false
	}
	if oldGK := cand.globalKey(); oldGK.Valid() {
		if _, claimed := st.seenGlobalKeys[oldGK]; claimed {
			return false
		}
	}
	if !nodeMatchesSpec(cand, kind, compType, hasProps) {
		return false
	}
	if cand.logicalSlotIndex(ci) != rc.slotIndex || cand.nodeFlowPath() != rc.flowPath {
		return false
	}
	ck, cHasKey := cand.nodeKey()
	return cHasKey == rc.meta.hasKey && (!cHasKey || ck == rc.meta.key)
}

func needMetaCold(rc reconcileContext) bool {
	return rc.flowPath != 0 ||
		rc.slotIndex != int32(rc.childIndex) ||
		rc.meta.hasKey ||
		rc.meta.globalKey.Valid() ||
		rc.meta.explicitID != "" ||
		len(rc.meta.scopeIDs) > 0 ||
		rc.inEachRow ||
		len(rc.meta.envScopes) > 0 ||
		rc.meta.theme != nil
}

func (t *treeStore) applyNodeCommon(
	st *phase1State,
	n *RenderNode,
	rc reconcileContext,
	ref *Ref,
	ownPrivate bool,
	migrated bool,
) {
	oldGK := n.globalKey()
	if oldGK.Valid() && oldGK != rc.meta.globalKey && t.globalKeys[oldGK] == n.id {
		delete(t.globalKeys, oldGK)
	}
	if rc.meta.globalKey.Valid() {
		if prevID, dup := st.seenGlobalKeys[rc.meta.globalKey]; dup && prevID != n.id {
			panic(errDuplicateGlobalKey)
		}
		st.seenGlobalKeys[rc.meta.globalKey] = n.id
		t.globalKeys[rc.meta.globalKey] = n.id
	}
	st.activeNodes[n.id] = struct{}{}
	n.parentPtr = rc.parent

	if migrated {
		n.dirty |= dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
	}
	wasPrivate := n.flags&flagOwnPrivate != 0
	if wasPrivate != ownPrivate {
		if ownPrivate {
			n.flags |= flagOwnPrivate
		} else {
			n.flags &^= flagOwnPrivate
		}
		n.dirty |= dirtyStyle | dirtySemantics
	}

	if n.cold == nil && !needMetaCold(rc) && ref == nil {
		return
	}
	c := n.ensureCold()
	c.slotIndex = rc.slotIndex
	c.flowPath = rc.flowPath
	c.key = rc.meta.key
	c.hasKey = rc.meta.hasKey
	c.globalKey = rc.meta.globalKey
	c.inEachRow = rc.inEachRow
	c.eachRowKey = rc.eachRowKey

	if c.explicitID != rc.meta.explicitID || !slices.Equal(c.scopeIDs, rc.meta.scopeIDs) {
		c.explicitID = rc.meta.explicitID
		c.scopeIDs = slices.Clone(rc.meta.scopeIDs)
		n.dirty |= dirtySemantics
	}
	if c.ref != ref {
		if c.ref != nil && c.ref.NodeID() == n.id {
			c.ref.unbind()
		}
		c.ref = ref
	}
	if ref != nil {
		ref.bind(n.id)
	}

	t.reconcileEnvScopes(n, rc.cx, rc.meta.envScopes)
	t.reconcileThemeScope(n, rc.cx, rc.meta.theme)
}

func (t *treeStore) reconcileEnvScopes(n *RenderNode, parentCx *Cx, next []envScopeSpec) {
	c := n.cold
	if c == nil && len(next) == 0 {
		return
	}
	old := c.envScopes
	if len(next) == 0 {
		for _, entry := range old {
			entry.scope.dep.version++
			t.markDepSubscribersInSubtree(n, entry.scope.dep)
		}
		clear(old)
		c.envScopes = nil
		return
	}

	curParent := parentCx.env
	out := make([]nodeEnvScope, len(next))
	for i, spec := range next {
		if i < len(old) && old[i].scope.keyID == spec.keyID {
			sc := old[i].scope
			sc.parent = curParent
			if !spec.equal(sc.val, spec.val) {
				sc.val = spec.val
				sc.dep.version++
				t.markDepSubscribersInSubtree(n, sc.dep)
			}
			out[i] = nodeEnvScope{scope: sc, equal: spec.equal}
			curParent = sc
			continue
		}
		if i < len(old) {
			old[i].scope.dep.version++
			t.markDepSubscribersInSubtree(n, old[i].scope.dep)
		}
		// Notify consumers reading the shadowed key from curParent (or defaultEnvDeps when unset).
		if shadowed := t.findEnvDep(curParent, spec.keyID); shadowed != nil {
			t.markDepSubscribersInSubtree(n, shadowed)
		}
		sc := &envScope{
			parent: curParent,
			keyID:  spec.keyID,
			val:    spec.val,
			dep:    &sourceCore{ownerApp: t.app},
		}
		out[i] = nodeEnvScope{scope: sc, equal: spec.equal}
		curParent = sc
	}
	for i := len(next); i < len(old); i++ {
		old[i].scope.dep.version++
		t.markDepSubscribersInSubtree(n, old[i].scope.dep)
	}
	c.envScopes = out
}

func (t *treeStore) reconcileThemeScope(n *RenderNode, parentCx *Cx, nextTheme *Theme) {
	c := n.cold
	if c == nil && nextTheme == nil {
		return
	}
	if nextTheme == nil {
		if c.theme == nil {
			return
		}
		oldDep := c.theme.dep
		c.theme = nil
		oldDep.version++
		t.markDepSubscribersInSubtree(n, oldDep)
		n.dirty |= dirtyStyle | dirtyPaint
		return
	}
	norm := normalizeTheme(nextTheme)
	if c.theme == nil {
		c.theme = &themeScopeCold{
			override: norm,
			dep:      &sourceCore{ownerApp: t.app},
		}
		if parentCx != nil && parentCx.themeDep != nil {
			t.markDepSubscribersInSubtree(n, parentCx.themeDep)
		}
		n.dirty |= dirtyStyle | dirtyPaint
		return
	}
	if *c.theme.override != *norm {
		c.theme.override = norm
		c.theme.dep.version++
		t.markDepSubscribersInSubtree(n, c.theme.dep)
		n.dirty |= dirtyStyle | dirtyPaint
	}
}

func (t *treeStore) syncNodeStyle(n *RenderNode, chain styleChain, paint *PaintBindings) {
	// Single-style static nodes (including semantic Theme colors) keep cold == nil.
	if chain.s1 == nil && chain.more == nil && paint == nil {
		nextDecl := Style{spec: chain.s0}
		hadExtra := n.cold != nil && (n.cold.styleChain.s0 != nil || n.cold.paintBindings != nil)
		if n.declaredStyle != nextDecl || hadExtra {
			n.declaredStyle = nextDecl
			if n.cold != nil {
				n.cold.styleChain = styleChain{}
				n.cold.paintBindings = nil
			}
			n.dirty |= dirtyStyle | dirtyLayout | dirtyPaint
		}
		return
	}
	c := n.ensureCold()
	declChanged := n.declaredStyle != (Style{})
	chainChanged := !c.styleChain.equal(chain)
	paintChanged := paintBindingsChanged(c.paintBindings, paint)
	if !declChanged && !chainChanged && !paintChanged {
		return
	}
	n.declaredStyle = Style{}
	c.styleChain = chain
	if paintChanged {
		if paint == nil {
			c.paintBindings = nil
		} else {
			cp := *paint
			c.paintBindings = &cp
		}
		n.dirty |= dirtyStyle | dirtyPaint
	}
	if declChanged || chainChanged {
		n.dirty |= dirtyStyle | dirtyLayout | dirtyPaint
	}
}

func paintBindingsChanged(a, b *PaintBindings) bool {
	if a == nil || b == nil {
		return a != b
	}
	if a.Style != nil || b.Style != nil {
		return true
	}
	return !sameSource(a.Background, b.Background) ||
		!sameSource(a.BorderColor, b.BorderColor) ||
		!sameSource(a.TextColor, b.TextColor) ||
		!sameSource(a.Opacity, b.Opacity) ||
		!sameSource(a.ScaleEffect, b.ScaleEffect) ||
		!sameSource(a.RotationEffect, b.RotationEffect)
}

func sameSource[T any](a, b Source[T]) bool {
	aNil, bNil := isNilSource(a), isNilSource(b)
	if aNil || bNil {
		return aNil && bNil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return any(a) == any(b)
}

func (t *treeStore) reconcileDiv(st *phase1State, elem *DivElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindDiv, nil, false)
	if node == nil {
		node = t.arena.alloc()
		node.kind = kindDiv
	}
	t.applyNodeCommon(st, node, rc, elem.ref, elem.private, migrated)
	t.syncNodeStyle(node, elem.style, elem.paint)
	oldChildren := node.children
	if len(elem.children) > 0 || len(oldChildren) > 0 {
		childCx := childCxForNode(rc.cx, node)
		node.children = t.reconcileContainerChildren(st, node, childCx, elem.children, oldChildren, migrated || rc.parentMigrated)
	}
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) reconcileText(st *phase1State, elem *TextElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindText, nil, false)
	if node == nil {
		node = t.arena.alloc()
		node.kind = kindText
	}
	t.applyNodeCommon(st, node, rc, elem.ref, elem.private, migrated)
	c := node.ensureCold()
	if c.text == nil {
		c.text = &textCold{content: elem.content}
		node.dirty |= dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics
	} else if c.text.content != elem.content {
		c.text.content = elem.content
		node.dirty |= dirtyLayout | dirtyPaint | dirtySemantics
	}
	t.syncNodeStyle(node, elem.style, elem.paint)
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) reconcileComponent(st *phase1State, elem mountedElement, rc reconcileContext) *RenderNode {
	compType := elem.mountedType()
	hasProps := elem.mountedHasProps()
	node, migrated := t.matchCandidate(st, &rc, kindComponent, compType, hasProps)
	created := false
	if node == nil {
		node = t.arena.alloc()
		node.kind = kindComponent
		c := node.ensureCold()
		c.comp = elem.createSlot()
		c.compType = compType
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
		st.pendingMount = append(st.pendingMount, node)
		created = true
	}
	t.applyNodeCommon(st, node, rc, nil, false, migrated)
	if !created {
		_ = elem.updateSlotProps(node.cold.comp)
	}
	childCx := childCxForNode(rc.cx, node)
	if t.needsBodyRebuild(node, created, migrated, rc.parentMigrated) {
		t.rebuildComponentBody(st, node, childCx, migrated || rc.parentMigrated)
		return node
	}
	if node.dirty&subDirtyReconcile != 0 {
		skipCx := *childCx
		skipCx.readTarget = nil
		t.reconcileExistingSubtree(st, node, &skipCx)
		node.dirty &^= dirtyReconcile | subDirtyReconcile
		return node
	}
	t.markExistingActive(st, node)
	return node
}

func (t *treeStore) rebuildComponentBody(st *phase1State, n *RenderNode, childCx *Cx, parentMigrated bool) {
	c := n.cold
	sub := c.buildSub
	rec := sub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			sub.abortRecord()
		}
	}()
	compCx := *childCx
	compCx.readTarget = rec
	compCx.scope = c.comp
	el := c.comp.comp.Build(&compCx)
	t.replaceSingleChild(st, n, &compCx, el, parentMigrated)
	sub.commitRecord()
	committed = true
	n.dirty &^= dirtyReconcile | subDirtyReconcile
}

func (t *treeStore) reconcileFunc(st *phase1State, elem *funcElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindFunc, nil, false)
	created := false
	if node == nil {
		node = t.arena.alloc()
		node.kind = kindFunc
		c := node.ensureCold()
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
		created = true
	}
	t.applyNodeCommon(st, node, rc, nil, false, migrated)
	node.ensureCold().buildFn = elem.fn
	childCx := childCxForNode(rc.cx, node)
	if t.needsBodyRebuild(node, created, migrated, rc.parentMigrated) {
		t.rebuildFuncBody(st, node, childCx, migrated || rc.parentMigrated)
		return node
	}
	if node.dirty&subDirtyReconcile != 0 {
		skipCx := *childCx
		skipCx.readTarget = nil
		t.reconcileExistingSubtree(st, node, &skipCx)
		node.dirty &^= dirtyReconcile | subDirtyReconcile
		return node
	}
	t.markExistingActive(st, node)
	return node
}

func (t *treeStore) needsBodyRebuild(n *RenderNode, created, migrated, parentMigrated bool) bool {
	if created || migrated || parentMigrated || n.dirty&dirtyReconcile != 0 {
		return true
	}
	return n.cold.buildSub.needsRun(t.app)
}

func (t *treeStore) rebuildFuncBody(st *phase1State, n *RenderNode, childCx *Cx, parentMigrated bool) {
	c := n.cold
	sub := c.buildSub
	rec := sub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			sub.abortRecord()
		}
	}()
	fnCx := *childCx
	fnCx.readTarget = rec
	el := c.buildFn(&fnCx)
	t.replaceSingleChild(st, n, &fnCx, el, parentMigrated)
	sub.commitRecord()
	committed = true
	n.dirty &^= dirtyReconcile | subDirtyReconcile
}

func (t *treeStore) replaceSingleChild(st *phase1State, parent *RenderNode, bodyCx *Cx, el Element, parentMigrated bool) {
	oldChildren := parent.children
	var used []bool
	if len(oldChildren) > 0 {
		used = make([]bool, len(oldChildren))
	}
	childRC := reconcileContext{
		cx:             bodyCx,
		parent:         parent,
		candidates:     oldChildren,
		used:           used,
		parentMigrated: parentMigrated,
	}
	newChild := t.reconcileSingleRoot(st, el, childRC)
	for ci, cand := range oldChildren {
		if cand == nil || used[ci] {
			continue
		}
		if _, active := st.activeNodes[cand.id]; active {
			continue
		}
		st.queueSubtreeDetach(cand)
	}
	if newChild != nil {
		newChild.parentPtr = parent
		parent.children = []*RenderNode{newChild}
	} else {
		parent.children = nil
	}
}
