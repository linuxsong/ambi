package core

const (
	arenaChunkSize  = 256
	arenaWarmChunks = 4
)

// nodeArena stores RenderNode chunks behind stable pointers so appending new
// chunks never relocates live nodes or invalidates parentPtr links.
// Generations strictly start at 1 and skip 0 on 40-bit wrap-around.
type nodeArena struct {
	chunks      []*[arenaChunkSize]RenderNode
	gens        []uint64
	free        []uint32
	liveInChunk []uint16
	pendingFree []NodeID
	liveCount   int
}

func (a *nodeArena) alloc() *RenderNode {
	var slot uint32
	if n := len(a.free); n > 0 {
		slot = a.free[n-1]
		a.free = a.free[:n-1]
	} else {
		slot = a.growSlot()
	}
	ci := int(slot / arenaChunkSize)
	oi := int(slot % arenaChunkSize)
	if a.gens[slot] == 0 {
		a.gens[slot] = 1
	}
	id := packNodeID(a.gens[slot], slot)
	node := &a.chunks[ci][oi]
	*node = RenderNode{
		id:       id,
		layoutID: invalidLayoutID,
		opacity:  1,
		zoom:     1,
	}
	a.liveInChunk[ci]++
	a.liveCount++
	return node
}

func (a *nodeArena) growSlot() uint32 {
	ci := len(a.chunks)
	a.chunks = append(a.chunks, new([arenaChunkSize]RenderNode))
	a.liveInChunk = append(a.liveInChunk, 0)
	base := uint32(ci * arenaChunkSize)
	if cap(a.gens) < int(base)+arenaChunkSize {
		grown := make([]uint64, int(base)+arenaChunkSize)
		copy(grown, a.gens)
		a.gens = grown
	} else {
		a.gens = a.gens[:int(base)+arenaChunkSize]
	}
	for i := arenaChunkSize - 1; i >= 1; i-- {
		slot := base + uint32(i)
		a.gens[slot] = 1
		a.free = append(a.free, slot)
	}
	a.gens[base] = 1
	return base
}

func (a *nodeArena) resolve(id NodeID) *RenderNode {
	if id == 0 {
		return nil
	}
	slot := nodeSlotIndex(id)
	ci := int(slot / arenaChunkSize)
	if ci >= len(a.chunks) || a.chunks[ci] == nil {
		return nil
	}
	n := &a.chunks[ci][slot%arenaChunkSize]
	if n.id != id || n.flags&flagDead != 0 {
		return nil
	}
	return n
}

func (a *nodeArena) resolveRaw(id NodeID) *RenderNode {
	if id == 0 {
		return nil
	}
	slot := nodeSlotIndex(id)
	ci := int(slot / arenaChunkSize)
	if ci >= len(a.chunks) || a.chunks[ci] == nil {
		return nil
	}
	n := &a.chunks[ci][slot%arenaChunkSize]
	if n.id != id {
		return nil
	}
	return n
}

func (a *nodeArena) markDead(n *RenderNode) {
	if n == nil || n.id == 0 || n.flags&flagDead != 0 {
		return
	}
	n.flags |= flagDead
	a.pendingFree = append(a.pendingFree, n.id)
}

func (a *nodeArena) drainPendingFree(onRecycle func(n *RenderNode)) {
	if len(a.pendingFree) == 0 {
		return
	}
	for _, id := range a.pendingFree {
		n := a.resolveRaw(id)
		if n == nil || n.flags&flagDead == 0 {
			continue
		}
		if onRecycle != nil {
			onRecycle(n)
		}
		slot := nodeSlotIndex(id)
		ci := int(slot / arenaChunkSize)
		*n = RenderNode{}
		nextGen := (a.gens[slot] + 1) & nodeGenMask
		if nextGen == 0 {
			nextGen = 1
		}
		a.gens[slot] = nextGen
		a.free = append(a.free, slot)
		if a.liveInChunk[ci] > 0 {
			a.liveInChunk[ci]--
		}
		if a.liveCount > 0 {
			a.liveCount--
		}
	}
	a.pendingFree = a.pendingFree[:0]
	a.shrinkWarmChunks()
}

func (a *nodeArena) shrinkWarmChunks() {
	last := len(a.chunks) - 1
	shrunk := false
	for last >= arenaWarmChunks && a.liveInChunk[last] == 0 {
		a.chunks[last] = nil
		a.chunks = a.chunks[:last]
		a.liveInChunk = a.liveInChunk[:last]
		last--
		shrunk = true
	}
	if !shrunk {
		return
	}
	limit := uint32(len(a.chunks) * arenaChunkSize)
	kept := a.free[:0]
	for _, slot := range a.free {
		if slot < limit {
			kept = append(kept, slot)
		}
	}
	a.free = kept
	a.gens = a.gens[:limit]
}

func (a *nodeArena) chunkCount() int {
	return len(a.chunks)
}
