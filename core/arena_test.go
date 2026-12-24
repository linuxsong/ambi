package core

import (
	"sync/atomic"
	"testing"
)

func TestNodeArenaChunkBoundaryAndABARetiredMaxGen(t *testing.T) {
	t.Parallel()
	var arena nodeArena

	// Allocate exact chunk boundary (256) and crossing node (257).
	nodes := make([]*RenderNode, arenaChunkSize+1)
	for i := range arenaChunkSize {
		nodes[i] = arena.alloc()
		if !nodes[i].id.Valid() {
			t.Fatalf("node %d got invalid NodeID", i)
		}
	}
	if got := arena.chunkCount(); got != 1 {
		t.Fatalf("chunkCount at %d = %d, want 1", arenaChunkSize, got)
	}
	nodes[arenaChunkSize] = arena.alloc()
	if got := arena.chunkCount(); got != 2 {
		t.Fatalf("chunkCount at %d = %d, want 2", arenaChunkSize+1, got)
	}

	// Keep chunk 0 alive and grow beyond arenaWarmChunks*2 chunks so shrinking
	// exercises both retiredMaxGen advancement and backing-slice shrinkage.
	anchor := nodes[0]
	total := arenaChunkSize * (arenaWarmChunks*2 + 2)
	extra := make([]*RenderNode, 0, total)
	extra = append(extra, nodes[1:]...)
	for len(extra)+1 < total {
		extra = append(extra, arena.alloc())
	}
	if arena.chunkCount() <= arenaWarmChunks {
		t.Fatalf("expected chunkCount > %d, got %d", arenaWarmChunks, arena.chunkCount())
	}
	peakCap := cap(arena.gens)
	peakPendingCap := cap(arena.pendingFree)

	// Record a tail slot ID, recycle it twice to bump its generation, then shrink.
	tailIdx := len(extra) - 1
	tailSlot := nodeSlotIndex(extra[tailIdx].id)
	oldTailID := extra[tailIdx].id
	arena.markDead(extra[tailIdx])
	arena.drainPendingFree(nil)
	if arena.resolve(oldTailID) != nil {
		t.Fatal("dead node must not resolve")
	}

	for _, n := range extra[:tailIdx] {
		arena.markDead(n)
	}
	if cap(arena.pendingFree) > peakPendingCap {
		peakPendingCap = cap(arena.pendingFree)
	}
	recycled := 0
	arena.drainPendingFree(func(*RenderNode) { recycled++ })
	if recycled != tailIdx {
		t.Fatalf("recycled = %d, want %d", recycled, tailIdx)
	}
	if arena.chunkCount() != arenaWarmChunks {
		t.Fatalf("chunkCount after shrink = %d, want %d", arena.chunkCount(), arenaWarmChunks)
	}
	if cap(arena.gens) >= peakCap {
		t.Fatalf("gens cap did not shrink after spike: got %d, peak %d", cap(arena.gens), peakCap)
	}
	if peakPendingCap >= arenaChunkSize*(arenaWarmChunks*2) && cap(arena.pendingFree) >= peakPendingCap {
		t.Fatalf("pendingFree cap did not shrink after spike: got %d, peak %d", cap(arena.pendingFree), peakPendingCap)
	}
	if arena.retiredMaxGen < nodeGeneration(oldTailID)+1 {
		t.Fatalf("retiredMaxGen = %d, want >= %d", arena.retiredMaxGen, nodeGeneration(oldTailID)+1)
	}
	if arena.resolve(anchor.id) != anchor {
		t.Fatal("live anchor node lost after shrink")
	}

	// Re-grow to the retired tail slot and verify generation strictly exceeds retired ID.
	var reallocated *RenderNode
	for range total {
		n := arena.alloc()
		if nodeSlotIndex(n.id) == tailSlot {
			reallocated = n
			break
		}
	}
	if reallocated == nil {
		t.Fatalf("did not reallocate tail slot %d", tailSlot)
	}
	if reallocated.id == oldTailID {
		t.Fatalf("ABA collision: reallocated NodeID equals oldTailID %d", oldTailID)
	}
	if nodeGeneration(reallocated.id) <= nodeGeneration(oldTailID) {
		t.Fatalf("reallocated gen %d <= old gen %d", nodeGeneration(reallocated.id), nodeGeneration(oldTailID))
	}
	if arena.resolve(oldTailID) != nil {
		t.Fatal("oldTailID must never alias reallocated node")
	}
}

func TestNodeArenaZeroAndInvalidResolve(t *testing.T) {
	t.Parallel()
	var arena nodeArena
	if arena.resolve(0) != nil {
		t.Fatal("resolve(0) must return nil")
	}
	if arena.resolve(packNodeID(1, 5000)) != nil {
		t.Fatal("out-of-range resolve must return nil")
	}
	n := arena.alloc()
	arena.markDead(n)
	arena.markDead(n) // idempotent
	if arena.resolve(n.id) != nil {
		t.Fatal("marked-dead node must return nil from resolve")
	}
	if arena.resolveRaw(n.id) != n {
		t.Fatal("marked-dead node must still resolve via resolveRaw before drain")
	}
	arena.drainPendingFree(nil)
	arena.drainPendingFree(nil) // empty fast path
	if arena.resolveRaw(n.id) != nil {
		t.Fatal("drained node must return nil from resolveRaw")
	}
}

func TestNodeArenaSlotLimitPanic(t *testing.T) {
	t.Parallel()
	var arena nodeArena
	arena.chunks = make([]*[arenaChunkSize]RenderNode, (nodeSlotMask+1)/arenaChunkSize)
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when exceeding 24-bit NodeID slot limit")
		}
	}()
	arena.growSlot()
}

func TestNodeArenaGenerationLimitAndVerifyIsolation(t *testing.T) {
	t.Parallel()
	var counter atomic.Uint64
	counter.Store(nodeGenMaxProd - 1)
	if got := nextProdGenFrom(&counter); got != nodeGenMaxProd {
		t.Fatalf("nextProdGenFrom = %d, want %d", got, nodeGenMaxProd)
	}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic when globalNodeGen reaches 39-bit production limit")
			}
		}()
		nextProdGenFrom(&counter)
	}()

	// Verification arena must never advance the production counter and must tag gens with nodeGenVerifyBit.
	var prodCounter atomic.Uint64
	verifyArena := nodeArena{isVerifyArena: true}
	if gen := verifyArena.nextGenFrom(&prodCounter); gen != (1 | nodeGenVerifyBit) {
		t.Fatalf("nextGenFrom verify gen = %#x, want %#x", gen, 1|nodeGenVerifyBit)
	}
	verifyArena.localGen = nodeGenMaxProd
	if gen := verifyArena.nextGenFrom(&prodCounter); gen != (1 | nodeGenVerifyBit) {
		t.Fatalf("wrapped verify gen = %#x, want %#x", gen, 1|nodeGenVerifyBit)
	}
	if prodCounter.Load() != 0 {
		t.Fatalf("verify arena incremented prodCounter to %d", prodCounter.Load())
	}
	n := verifyArena.alloc()
	if nodeGeneration(n.id)&nodeGenVerifyBit == 0 {
		t.Fatalf("verify node generation %#x missing nodeGenVerifyBit", nodeGeneration(n.id))
	}
	verifyArena.markDead(n)
	verifyArena.drainPendingFree(nil)
	if verifyArena.gens[nodeSlotIndex(n.id)]&nodeGenVerifyBit == 0 {
		t.Fatalf("recycled verify generation %#x missing nodeGenVerifyBit", verifyArena.gens[nodeSlotIndex(n.id)])
	}
	// Verify zero-skip on initial localGen=0.
	verifyArena2 := nodeArena{isVerifyArena: true}
	n2 := verifyArena2.alloc()
	if nodeGeneration(n2.id) != (1 | nodeGenVerifyBit) {
		t.Fatalf("initial verify generation = %#x, want %#x", nodeGeneration(n2.id), 1|nodeGenVerifyBit)
	}
}

func TestNodeArenaMildShrinkReusesGensCapacity(t *testing.T) {
	t.Parallel()
	var arena nodeArena
	// Grow to warm+1 chunks so shrinking keeps gens backing capacity without reallocating.
	nodes := make([]*RenderNode, arenaChunkSize*(arenaWarmChunks+1))
	for i := range nodes {
		nodes[i] = arena.alloc()
	}
	for _, n := range nodes[arenaChunkSize:] {
		arena.markDead(n)
	}
	arena.drainPendingFree(nil)
	if arena.chunkCount() != arenaWarmChunks {
		t.Fatalf("chunkCount = %d, want %d", arena.chunkCount(), arenaWarmChunks)
	}
	// Re-grow into the retained gens capacity.
	_ = arena.growSlot()
	if arena.chunkCount() != arenaWarmChunks+1 {
		t.Fatalf("regrown chunkCount = %d, want %d", arena.chunkCount(), arenaWarmChunks+1)
	}
	// Stale/live entry in pendingFree is safely ignored.
	live := nodes[0]
	arena.pendingFree = append(arena.pendingFree, live.id, packNodeID(99, 0))
	arena.drainPendingFree(nil)
	if arena.resolve(live.id) != live {
		t.Fatal("live node must survive stale pendingFree entry")
	}
}

func TestNodeArenaShrinkOversizedFreeAndPendingFree(t *testing.T) {
	t.Parallel()
	var arena nodeArena
	bigCount := arenaChunkSize * (arenaWarmChunks*2 + 2)
	nodes := make([]*RenderNode, bigCount)
	for i := range nodes {
		nodes[i] = arena.alloc()
	}
	// Mark all nodes except chunk 0 dead, leaving oversized free capacity after shrink.
	for _, n := range nodes[arenaChunkSize:] {
		arena.markDead(n)
	}
	arena.drainPendingFree(nil)
	if cap(arena.free) > arenaChunkSize*arenaWarmChunks || cap(arena.free) != len(arena.free) {
		t.Fatalf("free cap not tightly shrunk: len=%d cap=%d", len(arena.free), cap(arena.free))
	}
	if arena.pendingFree != nil {
		t.Fatalf("expected oversized empty pendingFree to be released, got cap=%d", cap(arena.pendingFree))
	}

	// R2-P2-1: Keep 1 live node in the last chunk so shrinkWarmChunks cannot shrink,
	// yet oversized empty pendingFree must still be released by drainPendingFree.
	lastChunkNodes := make([]*RenderNode, bigCount)
	for i := range lastChunkNodes {
		lastChunkNodes[i] = arena.alloc()
	}
	for _, n := range lastChunkNodes[:len(lastChunkNodes)-1] {
		arena.markDead(n)
	}
	arena.drainPendingFree(nil)
	if arena.pendingFree != nil {
		t.Fatalf("expected oversized empty pendingFree to be released with live tail node, got cap=%d", cap(arena.pendingFree))
	}
	if arena.resolve(lastChunkNodes[len(lastChunkNodes)-1].id) == nil {
		t.Fatal("tail live node lost after drainPendingFree")
	}
	arena.markDead(lastChunkNodes[len(lastChunkNodes)-1])
	arena.drainPendingFree(nil)

	// Verify non-empty pendingFree shrink branch directly when shrinking chunks.
	extra := make([]*RenderNode, arenaChunkSize*(arenaWarmChunks+1))
	for i := range extra {
		extra[i] = arena.alloc()
	}
	for _, n := range extra {
		arena.liveInChunk[int(nodeSlotIndex(n.id)/arenaChunkSize)] = 0
	}
	// Keep chunk 0 alive so warm chunks remain allocated while tail chunks shrink.
	arena.liveInChunk[0] = 1
	arena.free = make([]uint32, 1, bigCount)
	arena.free[0] = 0
	arena.pendingFree = make([]NodeID, 1, bigCount)
	arena.pendingFree[0] = nodes[0].id
	arena.shrinkWarmChunks()
	if cap(arena.free) >= bigCount || cap(arena.pendingFree) >= bigCount {
		t.Fatalf("oversized free/pendingFree not shrunk: free=%d pendingFree=%d", cap(arena.free), cap(arena.pendingFree))
	}
}
