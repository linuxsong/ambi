package core

import "sync/atomic"

const (
	arenaChunkSize   = 256
	arenaWarmChunks  = 4
	nodeGenVerifyBit = uint64(1) << 39
	nodeGenMaxProd   = nodeGenVerifyBit - 1
)

var globalNodeGen atomic.Uint64

func nextProdGenFrom(counter *atomic.Uint64) uint64 {
	for {
		cur := counter.Load()
		if cur >= nodeGenMaxProd {
			panic("core: globalNodeGen exceeded 39-bit production NodeID limit")
		}
		next := cur + 1
		if counter.CompareAndSwap(cur, next) {
			return next
		}
	}
}

// nodeArena stores RenderNode chunks behind stable pointers so growing the arena
// never relocates live nodes or invalidates parentPtr links.
// Production arenas allocate strictly increasing 39-bit generations from globalNodeGen
// (panicking on exhaustion rather than wrapping). Verification arenas use isolated
// localGen values tagged with nodeGenVerifyBit so oracle runs never perturb globalNodeGen.
type nodeArena struct {
	chunks        []*[arenaChunkSize]RenderNode
	gens          []uint64
	free          []uint32
	liveInChunk   []uint16
	pendingFree   []NodeID
	retiredMaxGen uint64
	liveCount     int
	localGen      uint64
	isVerifyArena bool
}

func (a *nodeArena) nextGenFrom(prodCounter *atomic.Uint64) uint64 {
	if a.isVerifyArena {
		a.localGen++
		if a.localGen == 0 || a.localGen >= nodeGenVerifyBit {
			a.localGen = 1
		}
		return a.localGen | nodeGenVerifyBit
	}
	return nextProdGenFrom(prodCounter)
}

func (a *nodeArena) nextGen() uint64 {
	return a.nextGenFrom(&globalNodeGen)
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
		a.gens[slot] = a.nextGen()
	}
	id := packNodeID(a.gens[slot], slot)
	node := &a.chunks[ci][oi]
	*node = RenderNode{
		id:       id,
		layoutID: invalidLayoutID,
		kind:     kindDiv,
		opacity:  1,
	}
	a.liveInChunk[ci]++
	a.liveCount++
	return node
}

func (a *nodeArena) growSlot() uint32 {
	ci := len(a.chunks)
	base64 := uint64(ci) * arenaChunkSize
	if base64+arenaChunkSize > uint64(nodeSlotMask)+1 {
		panic("core: nodeArena slot capacity exceeded 24-bit NodeID limit")
	}
	a.chunks = append(a.chunks, new([arenaChunkSize]RenderNode))
	a.liveInChunk = append(a.liveInChunk, 0)
	base := uint32(base64)
	need := int(base) + arenaChunkSize
	if cap(a.gens) < need {
		grown := make([]uint64, need)
		copy(grown, a.gens)
		a.gens = grown
	} else {
		a.gens = a.gens[:need]
	}
	initGen := a.nextGen()
	for i := arenaChunkSize - 1; i >= 1; i-- {
		slot := base + uint32(i)
		a.gens[slot] = initGen
		a.free = append(a.free, slot)
	}
	a.gens[base] = initGen
	return base
}

func (a *nodeArena) resolve(id NodeID) *RenderNode {
	n := a.resolveRaw(id)
	if n == nil || n.flags&flagDead != 0 {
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
	var batchGen uint64
	for _, id := range a.pendingFree {
		n := a.resolveRaw(id)
		if n == nil || n.flags&flagDead == 0 {
			continue
		}
		if onRecycle != nil {
			onRecycle(n)
		}
		if batchGen == 0 {
			batchGen = a.nextGen()
		}
		slot := nodeSlotIndex(id)
		ci := int(slot / arenaChunkSize)
		*n = RenderNode{}
		a.gens[slot] = batchGen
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
	if cap(a.pendingFree) > arenaChunkSize*arenaWarmChunks {
		a.pendingFree = nil
	}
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
	limit := len(a.chunks) * arenaChunkSize
	limitSlot := uint32(limit)
	kept := a.free[:0]
	for _, slot := range a.free {
		if slot < limitSlot {
			kept = append(kept, slot)
		}
	}
	a.free = kept
	if limit < len(a.gens) {
		for _, g := range a.gens[limit:] {
			if g > a.retiredMaxGen {
				a.retiredMaxGen = g
			}
		}
	}
	// Release oversized backing storage after peak spikes so retired slots retain zero tail memory.
	shrinkCapThreshold := limit + arenaChunkSize*arenaWarmChunks
	if cap(a.gens) > limit && cap(a.gens) >= shrinkCapThreshold {
		shrunkGens := make([]uint64, limit)
		copy(shrunkGens, a.gens[:limit])
		a.gens = shrunkGens
	} else {
		a.gens = a.gens[:limit]
	}
	if cap(a.free) >= shrinkCapThreshold && cap(a.free) > len(a.free) {
		shrunkFree := make([]uint32, len(a.free))
		copy(shrunkFree, a.free)
		a.free = shrunkFree
	}
	if cap(a.pendingFree) >= shrinkCapThreshold && cap(a.pendingFree) > len(a.pendingFree) {
		if len(a.pendingFree) == 0 {
			a.pendingFree = nil
		} else {
			shrunkPending := make([]NodeID, len(a.pendingFree))
			copy(shrunkPending, a.pendingFree)
			a.pendingFree = shrunkPending
		}
	}
}

func (a *nodeArena) chunkCount() int {
	return len(a.chunks)
}

func (a *nodeArena) forEachLive(fn func(*RenderNode)) {
	if a == nil || fn == nil || a.liveCount == 0 {
		return
	}
	for ci, chunk := range a.chunks {
		if chunk == nil || a.liveInChunk[ci] == 0 {
			continue
		}
		for oi := range chunk {
			n := &chunk[oi]
			if n.id != 0 && n.flags&flagDead == 0 {
				fn(n)
			}
		}
	}
}
