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
	if prevID, dup := st.seenScrollControllers[c]; dup && prevID != id {
		panic(errDuplicateScrollController)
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
	st.seenScrollControllers[c] = id
}

func (st *phase1State) removeSeenScrollControllerIfMatch(c *ScrollController, id NodeID) {
	if c == nil || !id.Valid() || st.seenScrollControllers == nil {
		return
	}
	if st.seenScrollControllers[c] != id {
		return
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
	if len(t.overlays) == 0 && t.virtualScrollCount == 0 && t.layoutBuilderCount == 0 {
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
