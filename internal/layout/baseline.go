package layout

// A baseline question reads the same inputs as a final layout, but promises
// only its size and first baseline. Neither table owns any geometry.
type baselineQueries struct {
	memo baselineList // reused only within this Compute
	deps baselineList // replayed when a child changes, never used for lookup
}

type baselineEntry struct {
	input cachedInput
	size  Size[float64]
	first optF64
	next  uint32
}

// Heads and links are entry indices plus one. Only nodes asked for a baseline
// need entries. Reuse detached chains as their parents start new generations.
type baselineList struct {
	heads   []uint32
	entries []baselineEntry
	free    uint32
}

func (l *baselineList) reset() {
	if len(l.entries) != 0 {
		clear(l.heads)
		l.entries = l.entries[:0]
		l.free = 0
	}
}

func (l *baselineList) has(id NodeID) bool {
	return int(id) < len(l.heads) && l.heads[id] != 0
}

func (l *baselineList) take(id NodeID) uint32 {
	if int(id) >= len(l.heads) {
		return 0
	}
	head := l.heads[id]
	l.heads[id] = 0
	return head
}

func (l *baselineList) release(head uint32) {
	if head == 0 {
		return
	}
	last := &l.entries[head-1]
	for last.next != 0 {
		last = &l.entries[last.next-1]
	}
	last.next, l.free = l.free, head
}

func (l *baselineList) find(id NodeID, in *layoutInput) *baselineEntry {
	if int(id) >= len(l.heads) {
		return nil
	}
	for i := l.heads[id]; i != 0; {
		e := &l.entries[i-1]
		// Intrinsic passes often differ only in the available space kind.
		// A definite known dimension can mask that kind in makeCacheKey.
		// Reject only definite mismatches, then compare the full keys.
		if e.input.sizingMode == in.sizingMode &&
			(in.knownDimensionsAreDefinite.Width || e.input.availableKind.Width == in.availableSpace.Width.Kind) &&
			(in.knownDimensionsAreDefinite.Height || e.input.availableKind.Height == in.availableSpace.Height.Kind) &&
			e.input.key() == cacheKeyFrom(in) {
			return e
		}
		i = e.next
	}
	return nil
}

func (l *baselineList) add(id NodeID, nodes int, entry baselineEntry) {
	if int(id) >= len(l.heads) {
		l.heads = append(l.heads, make([]uint32, nodes-len(l.heads))...)
	}
	entry.next = l.heads[id]
	if i := l.free; i != 0 {
		l.free = l.entries[i-1].next
		l.entries[i-1], l.heads[id] = entry, i
	} else {
		l.entries = append(l.entries, entry)
		l.heads[id] = uint32(len(l.entries))
	}
}

// Dropping a question about id also retires questions asked below it.
// Other answers cached by id may still depend on the same children, so
// propagate their next change conservatively until id starts a new generation.
func (t *Tree) dropBaselineEdge(id NodeID, evicted bool) {
	d := &t.baselines.deps
	head := d.take(id)
	if head == 0 {
		return
	}
	d.release(head)
	if evicted {
		t.nodes[id].evictedGen = t.nodes[t.nodes[id].parent].cacheGen
	}
	t.dropBaselineChildren(id, true)
}

func (t *Tree) dropBaselineChildren(parent NodeID, evicted bool) {
	for _, id := range t.childIDs(parent) {
		t.dropBaselineEdge(id, evicted)
	}
}

// A memo hit can be the first question asked by a new parent generation
// after revalidation. Register it even when no evaluation was needed.
func (t *Tree) recordBaselineDependency(id NodeID, in *layoutInput, e *baselineEntry) {
	d := &t.baselines.deps
	if t.nodes[id].hasParent && !t.checkActive() && d.find(id, in) == nil {
		d.add(id, len(t.nodes), *e)
	}
}

// Detach the old questions before asking them again. Recursive queries may
// grow the backing slice, so retain indices and copy each question by value.
func (t *Tree) baselinesUnchanged(id NodeID) bool {
	d := &t.baselines.deps
	head := d.take(id)
	defer d.release(head)
	for i := head; i != 0; {
		old := d.entries[i-1]
		got := t.computeChildLayout(id, old.input.unpack())
		if !size64BitEq(got.size, old.size) || !optBitEq(got.firstBaseline, old.first) {
			return false
		}
		i = old.next
	}
	return true
}
