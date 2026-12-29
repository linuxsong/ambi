package core

import (
	"errors"
	"maps"
)

var errDuplicateScrollController = errors.New("core: duplicate ScrollController within active UI trees")

func (st *phase1State) checkScrollControllerAvailable(c *ScrollController, id NodeID) {
	if c == nil {
		return
	}
	if prevID, dup := st.seenScrollControllers[c]; dup {
		if prevID != id {
			panic(errDuplicateScrollController)
		}
	} else if st.vsIncAudit != nil {
		st.vsIncAudit.checkPreFrameScrollController(c, id)
	}
	if st.tree.scrollControllerOwnerConflict(c) {
		panic(errDuplicateScrollController)
	}
}

func (st *phase1State) recordSeenScrollController(c *ScrollController, id NodeID) {
	if c == nil {
		return
	}
	if st.seenScrollControllers == nil {
		st.seenScrollControllers = make(map[*ScrollController]NodeID)
	}
	if st.gkUndo != nil {
		st.gkUndo.recordScrollCtrlBeforeWrite(st.seenScrollControllers, c)
		st.gkUndo.undoSetOvPendingScrollCtrl(c, id)
	}
	st.seenScrollControllers[c] = id
}

func (st *phase1State) removeSeenScrollControllerIfMatch(c *ScrollController, id NodeID) {
	if c == nil || !id.Valid() || st.seenScrollControllers == nil {
		return
	}
	if st.seenScrollControllers[c] != id {
		return
	}
	if st.gkUndo != nil {
		st.gkUndo.recordScrollCtrlBeforeWrite(st.seenScrollControllers, c)
		st.gkUndo.undoDeleteOvPendingScrollCtrlIfMatch(c, id)
	}
	delete(st.seenScrollControllers, c)
}

func (st *phase1State) setNodeScrollController(sc *scrollCold, id NodeID, next *ScrollController) {
	if sc == nil {
		return
	}
	if sc.controller != nil && sc.controller != next {
		st.removeSeenScrollControllerIfMatch(sc.controller, id)
	}
	sc.controller = next
	if next != nil {
		st.recordSeenScrollController(next, id)
	}
}

func (t *treeStore) scrollControllerOwnerConflict(c *ScrollController) bool {
	if c == nil || c.ownerTree == nil || c.ownerTree == t {
		return false
	}
	return t.verifySourceTree == nil || c.ownerTree != t.verifySourceTree
}

// commitScrollControllers is the sole authoritative mutator of
// treeStore.scrollControllers and external ScrollController bindings.
func (t *treeStore) commitScrollControllers(next map[*ScrollController]NodeID) {
	if t == nil || (len(t.scrollControllers) == 0 && len(next) == 0) {
		return
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	for c, oldID := range t.scrollControllers {
		if _, stillHere := next[c]; !stillHere && writeExternal && c.ownerTree == t && c.boundNode == oldID {
			c.unbind()
		}
	}
	if writeExternal {
		for c, newID := range next {
			c.bindToTree(t, newID)
		}
	}
	if len(next) == 0 {
		t.scrollControllers = nil
		return
	}
	t.scrollControllers = next
}

func (t *treeStore) commitPhase1ScrollControllers(st *phase1State) {
	if len(t.overlays) == 0 && t.virtualScrollCount == 0 {
		t.commitScrollControllers(st.seenScrollControllers)
		return
	}
	merged := make(map[*ScrollController]NodeID, len(st.seenScrollControllers)+len(t.scrollControllers))
	maps.Copy(merged, st.seenScrollControllers)
	for c, id := range t.scrollControllers {
		if _, already := merged[c]; already {
			continue
		}
		n := t.arena.resolve(id)
		if n == nil {
			continue
		}
		if isDeferredDescendantPreservedByPhase1(st, n) {
			merged[c] = id
		}
	}
	t.commitScrollControllers(merged)
}

func collectLiveScrollControllersInto(root *RenderNode, dst *map[*ScrollController]NodeID) {
	if root == nil {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if c := nodeScrollController(n); c != nil {
			if *dst == nil {
				*dst = make(map[*ScrollController]NodeID)
			}
			(*dst)[c] = n.id
		}
		if n.isOverlayHost() {
			ov := n.overlayCold()
			if ov == nil || ov.state != overlayActive {
				return
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
}

func (t *treeStore) collectLiveScrollControllers(root *RenderNode) map[*ScrollController]NodeID {
	if t == nil || root == nil {
		return nil
	}
	var live map[*ScrollController]NodeID
	collectLiveScrollControllersInto(root, &live)
	return live
}

func (t *treeStore) commitStagedScrollControllers(staged *map[*ScrollController]NodeID) {
	if t == nil || staged == nil || (len(t.scrollControllers) == 0 && len(*staged) == 0) {
		return
	}
	writeExternal := !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
	for c, oldID := range t.scrollControllers {
		if _, stillHere := (*staged)[c]; !stillHere && writeExternal && c.ownerTree == t && c.boundNode == oldID {
			c.unbind()
		}
	}
	if writeExternal {
		for c, newID := range *staged {
			c.bindToTree(t, newID)
		}
	}
	if len(*staged) == 0 {
		if t.scrollControllers != nil {
			clear(t.scrollControllers)
			if *staged == nil {
				*staged = t.scrollControllers
			}
			t.scrollControllers = nil
		}
		return
	}
	t.scrollControllers, *staged = *staged, t.scrollControllers
	clear(*staged)
}

func (t *treeStore) commitLiveScrollControllers(root *RenderNode) {
	if t == nil {
		return
	}
	t.commitScrollControllers(t.collectLiveScrollControllers(root))
}

func (t *treeStore) pruneDeadScrollControllers() {
	if t == nil || len(t.scrollControllers) == 0 {
		return
	}
	var next map[*ScrollController]NodeID
	for c, id := range t.scrollControllers {
		if n := t.arena.resolve(id); n == nil || nodeScrollController(n) != c {
			continue
		}
		if next == nil {
			next = make(map[*ScrollController]NodeID, len(t.scrollControllers))
		}
		next[c] = id
	}
	if len(next) == len(t.scrollControllers) {
		return
	}
	t.commitScrollControllers(next)
}

func findLiveScrollControllerNode(root *RenderNode, c *ScrollController) *RenderNode {
	if root == nil || c == nil || root.flags&flagDead != 0 {
		return nil
	}
	if found := findLiveScrollControllerNodeInMain(root, c); found != nil {
		return found
	}
	return findLiveScrollControllerNodeInActiveOverlays(root, c)
}

func findLiveScrollControllerNodeInMain(n *RenderNode, c *ScrollController) *RenderNode {
	if n == nil || n.flags&flagDead != 0 {
		return nil
	}
	if nodeScrollController(n) == c {
		return n
	}
	if n.isOverlayHost() {
		return nil
	}
	for _, ch := range n.children {
		if found := findLiveScrollControllerNodeInMain(ch, c); found != nil {
			return found
		}
	}
	return nil
}

func findLiveScrollControllerNodeInActiveOverlays(n *RenderNode, c *ScrollController) *RenderNode {
	if n == nil || n.flags&flagDead != 0 {
		return nil
	}
	if n.isOverlayHost() {
		ov := n.overlayCold()
		if ov == nil || ov.state != overlayActive {
			return nil
		}
		for _, ch := range n.children {
			if found := findLiveScrollControllerNodeInMain(ch, c); found != nil {
				return found
			}
		}
		for _, ch := range n.children {
			if found := findLiveScrollControllerNodeInActiveOverlays(ch, c); found != nil {
				return found
			}
		}
		return nil
	}
	for _, ch := range n.children {
		if found := findLiveScrollControllerNodeInActiveOverlays(ch, c); found != nil {
			return found
		}
	}
	return nil
}

func findLiveRefNode(root *RenderNode, r *Ref) *RenderNode {
	if root == nil || r == nil || root.flags&flagDead != 0 {
		return nil
	}
	if found := findLiveRefNodeInMain(root, r); found != nil {
		return found
	}
	return findLiveRefNodeInActiveOverlays(root, r)
}

func findLiveRefNodeInMain(n *RenderNode, r *Ref) *RenderNode {
	if n == nil || n.flags&flagDead != 0 {
		return nil
	}
	if nodeRef(n) == r {
		return n
	}
	if n.isOverlayHost() {
		return nil
	}
	for _, ch := range n.children {
		if found := findLiveRefNodeInMain(ch, r); found != nil {
			return found
		}
	}
	return nil
}

func findLiveRefNodeInActiveOverlays(n *RenderNode, r *Ref) *RenderNode {
	if n == nil || n.flags&flagDead != 0 {
		return nil
	}
	if n.isOverlayHost() {
		ov := n.overlayCold()
		if ov == nil || ov.state != overlayActive {
			return nil
		}
		for _, ch := range n.children {
			if found := findLiveRefNodeInMain(ch, r); found != nil {
				return found
			}
		}
		for _, ch := range n.children {
			if found := findLiveRefNodeInActiveOverlays(ch, r); found != nil {
				return found
			}
		}
		return nil
	}
	for _, ch := range n.children {
		if found := findLiveRefNodeInActiveOverlays(ch, r); found != nil {
			return found
		}
	}
	return nil
}

func (p *framePipeline) resolvePendingScrollController(c *ScrollController, st *presentRestartState, s *overlayScratch) NodeID {
	if c == nil || p.tree == nil {
		return 0
	}
	if s != nil {
		if id, ok := s.ovPendingScrollControllers[c]; ok {
			return id
		}
		if id, ok := s.frameScrollControllers[c]; ok {
			return id
		}
	}
	if s == nil && st != nil && st.needLiveScrollCtrlCommit {
		if found := findLiveScrollControllerNode(p.tree.rootNode(), c); found != nil {
			return found.id
		}
		return 0
	}
	if st != nil && st.phase1ScrollPending {
		if id, ok := st.phase1ScrollControllers[c]; ok {
			return id
		}
	}
	if id, ok := p.tree.scrollControllers[c]; ok {
		if n := p.tree.arena.resolve(id); n != nil && nodeScrollController(n) == c {
			if st != nil && st.phase1ScrollPending && enclosingOverlayID(n) == 0 {
				return 0
			}
			return id
		}
	}
	return 0
}

func (p *framePipeline) resolvePendingRef(r *Ref, st *presentRestartState, s *overlayScratch) NodeID {
	if r == nil || p.tree == nil {
		return 0
	}
	if s != nil {
		if id, ok := s.ovPendingRefs[r]; ok {
			return id
		}
		if id, ok := s.frameRefs[r]; ok {
			return id
		}
	}
	if s == nil && ((st != nil && st.needLiveRefCommit) || p.pendingBindingsSync) {
		if found := findLiveRefNode(p.tree.rootNode(), r); found != nil {
			return found.id
		}
		return 0
	}
	if st != nil && st.phase1RefsPending {
		if id, ok := st.phase1Refs[r]; ok {
			return id
		}
	}
	if id, ok := p.tree.refs[r]; ok {
		if n := p.tree.arena.resolve(id); n != nil && nodeRef(n) == r {
			if st != nil && st.phase1RefsPending && enclosingOverlayID(n) == 0 {
				return 0
			}
			return id
		}
	}
	return 0
}
