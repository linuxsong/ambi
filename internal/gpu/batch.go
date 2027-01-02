package gpu

import (
	"cmp"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// disableBatching disables spatial batching, stage-2 geometric culling, and
// scissor normalization so tests can compare pixels against the unbatched path.
var disableBatching = false

const (
	spatialGridDim       = 16
	spatialCellCount     = spatialGridDim * spatialGridDim // 256
	minSpatialCellSize   = 16
	maxCellsPerItem      = 16 // first reachable overflow in a 16x16 grid is 18 (3x6 or 2x9)
	maxSpatialPerCell    = 64
	maxLargeItems        = 32
	maxBatchItemsPerPass = 4096
	minSortedInstances   = 128 // retain small staging arrays across frames

	// Bounds beyond maxSafeBatchCoord or linear layer matrices beyond
	// maxSafeLinearMatrix fall back to conservative barriers so float32 raster
	// rounding cannot exceed the CPU-computed pixel envelope.
	maxSafeBatchCoord   = 1 << 20
	maxSafeLinearMatrix = 1024
	maxSafeExtraSlack   = 4.0
)

type batchKind uint8

const (
	batchQuad batchKind = iota
	batchShadow
	batchGlyph
	batchMask
	batchGradMask
	batchImage
	batchLayer
	batchKindCount
)

type batchKey struct {
	kind      batchKind
	variant   uint8
	scissorID uint32
	material  uint64
}

type rawBatchItem struct {
	box        [4]float64
	extraSlack float64
	material   uint64
	scissor    [4]uint32
	srcStart   uint32
	srcEnd     uint32
	next       int32
	kind       batchKind
	variant    uint8
	barrier    bool
}

// spatialNode is a compact 28-byte entry stored in spatialPool or largeNodes.
type spatialNode struct {
	box   [4]int32
	order uint32
	keyID uint32
	next  int32
}

type batchItem struct {
	order    uint32
	keyID    uint32
	keyRank  uint32
	seq      uint32
	srcStart uint32
	srcEnd   uint32
}

type keyRankEntry struct {
	key batchKey
	id  uint32
}

type instanceRun struct {
	start uint32
	end   uint32
}

type drawBatch struct {
	kind     batchKind
	start    uint32
	end      uint32
	refIndex uint32
	runStart uint32
	runEnd   uint32
	scissor  [4]uint32
}

// batcher groups per-frame spatial batching state and scratch buffers inside
// Context so steady-state frames incur zero heap allocations.
type batcher struct {
	active bool

	rawItems    []rawBatchItem
	passHeads   []int32
	passTails   []int32
	passBatches [][2]uint32

	spatialCells    [spatialCellCount]int32
	spatialCellLens [spatialCellCount]uint8
	spatialPool     []spatialNode
	largeNodes      []spatialNode

	scissorTable [][4]uint32
	scissorIDs   map[[4]uint32]uint32
	keys         []batchKey
	keyIDs       map[batchKey]uint32
	keyRanks     []uint32
	keySortBuf   []keyRankEntry

	batchItems  []batchItem
	orderedRuns []instanceRun
	drawBatches []drawBatch
	batchGroups []webgpu.BindGroup

	sortedQuadData     []quadInstance
	sortedGlyphData    []glyphInstance
	sortedShadowData   []shadowInstance
	sortedImageData    []imageInstance
	sortedMaskData     []glyphInstance
	sortedGradMaskData []gradMaskInstance
	sortedLayerData    []layerInstance

	uploaded     [batchKindCount]uint32
	usedSorted   [batchKindCount]bool
	sortedLowUse [batchKindCount]lowUseFrames
}

func (b *batcher) resetRaw(passCount int) {
	b.active = false
	b.rawItems = b.rawItems[:0]
	b.passHeads = slices.Grow(b.passHeads[:0], passCount)[:passCount]
	b.passTails = slices.Grow(b.passTails[:0], passCount)[:passCount]
	for i := range passCount {
		b.passHeads[i] = -1
		b.passTails[i] = -1
	}
	b.passBatches = slices.Grow(b.passBatches[:0], passCount)[:passCount]
	clear(b.passBatches)
	b.orderedRuns = b.orderedRuns[:0]
	b.drawBatches = b.drawBatches[:0]
	b.uploaded = [batchKindCount]uint32{}
	b.usedSorted = [batchKindCount]bool{}
}

func (b *batcher) addItem(pass uint16, kind batchKind, variant uint8, scissor [4]uint32, material uint64, srcStart, srcEnd uint32, box [4]float64, extraSlack float64, barrier bool) {
	if srcEnd <= srcStart {
		return
	}
	idx := int32(len(b.rawItems))
	b.rawItems = append(b.rawItems, rawBatchItem{
		box:        box,
		extraSlack: extraSlack,
		material:   material,
		scissor:    scissor,
		srcStart:   srcStart,
		srcEnd:     srcEnd,
		next:       -1,
		kind:       kind,
		variant:    variant,
		barrier:    barrier,
	})
	p := int(pass)
	if tail := b.passTails[p]; tail >= 0 {
		b.rawItems[tail].next = idx
	} else {
		b.passHeads[p] = idx
	}
	b.passTails[p] = idx
}

func (b *batcher) finalize(c *Context, width, height int) {
	b.active = true
	if b.scissorIDs == nil {
		b.scissorIDs = map[[4]uint32]uint32{}
	}
	if b.keyIDs == nil {
		b.keyIDs = map[batchKey]uint32{}
	}
	b.processPass(0, width, height)
	for i := range c.pages {
		pg := &c.pages[i]
		b.processPass(i+1, pg.width, pg.height)
	}
	b.compact(c)
}

func (b *batcher) processPass(pass, targetW, targetH int) {
	batchStart := uint32(len(b.drawBatches))
	if b.passHeads[pass] < 0 {
		b.passBatches[pass] = [2]uint32{batchStart, batchStart}
		return
	}

	defaultScissor := [4]uint32{0, 0, uint32(max(targetW, 0)), uint32(max(targetH, 0))}
	b.resetSegmentTables(defaultScissor)
	b.batchItems = b.batchItems[:0]
	b.resetSpatialIndex()

	cellSize := max((max(targetW, targetH)+spatialGridDim-1)/spatialGridDim, minSpatialCellSize)
	var barrierOrder, maxSeenOrder uint32
	hasItems, indexNonEmpty := false, false

	flush := func() {
		b.flushSegment()
		b.resetSegmentTables(defaultScissor)
		indexNonEmpty = false
		b.resetSpatialIndex()
		if hasItems {
			barrierOrder = maxSeenOrder + 1
		}
	}

	for rawIdx := b.passHeads[pass]; rawIdx >= 0; rawIdx = b.rawItems[rawIdx].next {
		item := &b.rawItems[rawIdx]
		if item.barrier {
			if item.scissor[2] == 0 || item.scissor[3] == 0 {
				continue
			}
			if len(b.batchItems) == maxBatchItemsPerPass {
				flush()
			} else if indexNonEmpty {
				barrierOrder = maxSeenOrder + 1
				b.resetSpatialIndex()
				indexNonEmpty = false
			}
			scissorID := b.internScissor(item.scissor)
			keyID := b.internKey(batchKey{kind: item.kind, variant: item.variant, scissorID: scissorID, material: item.material})
			order := barrierOrder
			maxSeenOrder = order
			hasItems = true
			b.batchItems = append(b.batchItems, batchItem{
				order:    order,
				keyID:    keyID,
				seq:      uint32(len(b.batchItems)),
				srcStart: item.srcStart,
				srcEnd:   item.srcEnd,
			})
			barrierOrder = maxSeenOrder + 1
			continue
		}

		box, insideScissor, ok := clampBoxToPixels(item.box, item.extraSlack, item.scissor, targetW, targetH)
		if !ok {
			continue
		}
		if len(b.batchItems) == maxBatchItemsPerPass {
			flush()
		}

		var scissorID uint32
		if !insideScissor {
			scissorID = b.internScissor(item.scissor)
		}
		keyID := b.internKey(batchKey{kind: item.kind, variant: item.variant, scissorID: scissorID, material: item.material})

		cx0 := min(max(int(box[0])/cellSize, 0), spatialGridDim-1)
		cy0 := min(max(int(box[1])/cellSize, 0), spatialGridDim-1)
		cx1 := min(max(int(box[2]-1)/cellSize, 0), spatialGridDim-1)
		cy1 := min(max(int(box[3]-1)/cellSize, 0), spatialGridDim-1)
		isLarge := (cx1-cx0+1)*(cy1-cy0+1) > maxCellsPerItem

		overflow := false
		if isLarge {
			overflow = len(b.largeNodes) >= maxLargeItems
		} else {
			for cy := cy0; cy <= cy1 && !overflow; cy++ {
				row := cy * spatialGridDim
				for cx := cx0; cx <= cx1; cx++ {
					if b.spatialCellLens[row+cx] >= maxSpatialPerCell {
						overflow = true
						break
					}
				}
			}
		}

		order := barrierOrder
		if overflow {
			if hasItems {
				barrierOrder = maxSeenOrder + 1
				order = barrierOrder
			}
			b.resetSpatialIndex()
			indexNonEmpty = false
		} else {
			for i := range b.largeNodes {
				n := &b.largeNodes[i]
				if boxesOverlap(n.box, box) {
					cand := n.order
					if n.keyID != keyID {
						cand++
					}
					if cand > order {
						order = cand
					}
				}
			}
			for cy := cy0; cy <= cy1; cy++ {
				row := cy * spatialGridDim
				for cx := cx0; cx <= cx1; cx++ {
					for ni := b.spatialCells[row+cx]; ni >= 0; {
						n := &b.spatialPool[ni]
						if boxesOverlap(n.box, box) {
							cand := n.order
							if n.keyID != keyID {
								cand++
							}
							if cand > order {
								order = cand
							}
						}
						ni = n.next
					}
				}
			}
		}

		if !hasItems || order > maxSeenOrder {
			maxSeenOrder = order
		}
		hasItems = true

		if isLarge {
			b.largeNodes = append(b.largeNodes, spatialNode{
				box:   box,
				order: order,
				keyID: keyID,
				next:  -1,
			})
		} else {
			for cy := cy0; cy <= cy1; cy++ {
				row := cy * spatialGridDim
				for cx := cx0; cx <= cx1; cx++ {
					cell := row + cx
					idx := int32(len(b.spatialPool))
					b.spatialPool = append(b.spatialPool, spatialNode{
						box:   box,
						order: order,
						keyID: keyID,
						next:  b.spatialCells[cell],
					})
					b.spatialCells[cell] = idx
					b.spatialCellLens[cell]++
				}
			}
		}
		indexNonEmpty = true

		b.batchItems = append(b.batchItems, batchItem{
			order:    order,
			keyID:    keyID,
			seq:      uint32(len(b.batchItems)),
			srcStart: item.srcStart,
			srcEnd:   item.srcEnd,
		})
	}

	if len(b.batchItems) > 0 {
		b.flushSegment()
	}
	b.passBatches[pass] = [2]uint32{batchStart, uint32(len(b.drawBatches))}
}

func (b *batcher) resetSegmentTables(defaultScissor [4]uint32) {
	b.scissorTable = b.scissorTable[:0]
	clear(b.scissorIDs)
	b.scissorTable = append(b.scissorTable, defaultScissor)
	b.scissorIDs[defaultScissor] = 0
	b.keys = b.keys[:0]
	clear(b.keyIDs)
	b.keyRanks = b.keyRanks[:0]
}

func (b *batcher) resetSpatialIndex() {
	for i := range b.spatialCells {
		b.spatialCells[i] = -1
		b.spatialCellLens[i] = 0
	}
	b.spatialPool = b.spatialPool[:0]
	b.largeNodes = b.largeNodes[:0]
}

func (b *batcher) internScissor(s [4]uint32) uint32 {
	if id, ok := b.scissorIDs[s]; ok {
		return id
	}
	id := uint32(len(b.scissorTable))
	b.scissorTable = append(b.scissorTable, s)
	b.scissorIDs[s] = id
	return id
}

func (b *batcher) internKey(k batchKey) uint32 {
	if id, ok := b.keyIDs[k]; ok {
		return id
	}
	id := uint32(len(b.keys))
	b.keys = append(b.keys, k)
	b.keyIDs[k] = id
	return id
}

func (b *batcher) flushSegment() {
	if len(b.batchItems) == 0 {
		return
	}
	n := len(b.keys)
	b.keySortBuf = slices.Grow(b.keySortBuf[:0], n)[:n]
	for i, k := range b.keys {
		b.keySortBuf[i] = keyRankEntry{key: k, id: uint32(i)}
	}
	slices.SortFunc(b.keySortBuf, compareKeyRankEntry)
	b.keyRanks = slices.Grow(b.keyRanks[:0], n)[:n]
	for rank, e := range b.keySortBuf {
		b.keyRanks[e.id] = uint32(rank)
	}
	for i := range b.batchItems {
		b.batchItems[i].keyRank = b.keyRanks[b.batchItems[i].keyID]
	}
	slices.SortFunc(b.batchItems, compareBatchItem)

	for i := 0; i < len(b.batchItems); {
		first := b.batchItems[i]
		runStart := uint32(len(b.orderedRuns))
		b.orderedRuns = append(b.orderedRuns, instanceRun{start: first.srcStart, end: first.srcEnd})
		j := i + 1
		for j < len(b.batchItems) && b.batchItems[j].order == first.order && b.batchItems[j].keyID == first.keyID {
			item := b.batchItems[j]
			last := &b.orderedRuns[len(b.orderedRuns)-1]
			if item.srcStart == last.end {
				last.end = item.srcEnd
			} else {
				b.orderedRuns = append(b.orderedRuns, instanceRun{start: item.srcStart, end: item.srcEnd})
			}
			j++
		}
		k := b.keys[first.keyID]
		b.drawBatches = append(b.drawBatches, drawBatch{
			kind:     k.kind,
			refIndex: first.srcStart,
			runStart: runStart,
			runEnd:   uint32(len(b.orderedRuns)),
			scissor:  b.scissorTable[k.scissorID],
		})
		i = j
	}
	b.batchItems = b.batchItems[:0]
}

func (b *batcher) compact(c *Context) {
	var keptCount [batchKindCount]uint32
	var needsCompact [batchKindCount]bool
	for i := range b.drawBatches {
		db := &b.drawBatches[i]
		if db.runEnd-db.runStart != 1 {
			needsCompact[db.kind] = true
		}
		for _, r := range b.orderedRuns[db.runStart:db.runEnd] {
			keptCount[db.kind] += r.end - r.start
		}
	}

	rawLens := [batchKindCount]uint32{
		batchQuad:     uint32(len(c.quadData)),
		batchShadow:   uint32(len(c.shadowData)),
		batchGlyph:    uint32(len(c.glyphData)),
		batchMask:     uint32(len(c.maskData)),
		batchGradMask: uint32(len(c.gradMaskData)),
		batchImage:    uint32(len(c.imageData)),
		batchLayer:    uint32(len(c.layerData)),
	}

	var zeroCopy [batchKindCount]bool
	for k := range batchKindCount {
		if keptCount[k] == 0 {
			continue
		}
		if !needsCompact[k] && keptCount[k] == rawLens[k] {
			zeroCopy[k] = true
			b.uploaded[k] = keptCount[k]
			b.usedSorted[k] = false
		} else {
			b.usedSorted[k] = true
			b.uploaded[k] = keptCount[k]
		}
	}

	b.sortedQuadData = reserveSorted(b, batchQuad, b.sortedQuadData)
	b.sortedShadowData = reserveSorted(b, batchShadow, b.sortedShadowData)
	b.sortedGlyphData = reserveSorted(b, batchGlyph, b.sortedGlyphData)
	b.sortedMaskData = reserveSorted(b, batchMask, b.sortedMaskData)
	b.sortedGradMaskData = reserveSorted(b, batchGradMask, b.sortedGradMaskData)
	b.sortedImageData = reserveSorted(b, batchImage, b.sortedImageData)
	b.sortedLayerData = reserveSorted(b, batchLayer, b.sortedLayerData)

	for i := range b.drawBatches {
		db := &b.drawBatches[i]
		if zeroCopy[db.kind] {
			r := b.orderedRuns[db.runStart]
			db.start, db.end = r.start, r.end
			continue
		}
		runs := b.orderedRuns[db.runStart:db.runEnd]
		switch db.kind {
		case batchQuad:
			db.start, b.sortedQuadData = appendCompactRuns(b.sortedQuadData, c.quadData, runs)
			db.end = uint32(len(b.sortedQuadData))
		case batchShadow:
			db.start, b.sortedShadowData = appendCompactRuns(b.sortedShadowData, c.shadowData, runs)
			db.end = uint32(len(b.sortedShadowData))
		case batchGlyph:
			db.start, b.sortedGlyphData = appendCompactRuns(b.sortedGlyphData, c.glyphData, runs)
			db.end = uint32(len(b.sortedGlyphData))
		case batchMask:
			db.start, b.sortedMaskData = appendCompactRuns(b.sortedMaskData, c.maskData, runs)
			db.end = uint32(len(b.sortedMaskData))
		case batchGradMask:
			db.start, b.sortedGradMaskData = appendCompactRuns(b.sortedGradMaskData, c.gradMaskData, runs)
			db.end = uint32(len(b.sortedGradMaskData))
		case batchImage:
			db.start, b.sortedImageData = appendCompactRuns(b.sortedImageData, c.imageData, runs)
			db.end = uint32(len(b.sortedImageData))
		case batchLayer:
			db.start, b.sortedLayerData = appendCompactRuns(b.sortedLayerData, c.layerData, runs)
			db.end = uint32(len(b.sortedLayerData))
		}
	}
}

func reserveSorted[T any](b *batcher, kind batchKind, dst []T) []T {
	var count uint32
	if b.usedSorted[kind] {
		count = b.uploaded[kind]
	}
	if b.sortedLowUse[kind].shrink(uint64(count), uint64(cap(dst)), minSortedInstances) {
		return make([]T, 0, max(minSortedInstances, cap(dst)/2))
	}
	return slices.Grow(dst[:0], int(count))
}

func appendCompactRuns[T any](dst []T, src []T, runs []instanceRun) (uint32, []T) {
	start := uint32(len(dst))
	for _, r := range runs {
		dst = append(dst, src[r.start:r.end]...)
	}
	return start, dst
}

func (b *batcher) uploadBytes(c *Context, kind batchKind) []byte {
	if b.uploaded[kind] == 0 {
		return nil
	}
	switch kind {
	case batchQuad:
		if b.usedSorted[batchQuad] {
			return bytesOf(b.sortedQuadData)
		}
		return bytesOf(c.quadData)
	case batchShadow:
		if b.usedSorted[batchShadow] {
			return bytesOf(b.sortedShadowData)
		}
		return bytesOf(c.shadowData)
	case batchGlyph:
		if b.usedSorted[batchGlyph] {
			return bytesOf(b.sortedGlyphData)
		}
		return bytesOf(c.glyphData)
	case batchMask:
		if b.usedSorted[batchMask] {
			return bytesOf(b.sortedMaskData)
		}
		return bytesOf(c.maskData)
	case batchGradMask:
		if b.usedSorted[batchGradMask] {
			return bytesOf(b.sortedGradMaskData)
		}
		return bytesOf(c.gradMaskData)
	case batchImage:
		if b.usedSorted[batchImage] {
			return bytesOf(b.sortedImageData)
		}
		return bytesOf(c.imageData)
	case batchLayer:
		if b.usedSorted[batchLayer] {
			return bytesOf(b.sortedLayerData)
		}
		return bytesOf(c.layerData)
	}
	return nil
}

func compareKeyRankEntry(a, b keyRankEntry) int {
	return cmp.Or(
		cmp.Compare(a.key.kind, b.key.kind),
		cmp.Compare(a.key.material, b.key.material),
		cmp.Compare(a.key.scissorID, b.key.scissorID),
	)
}

func compareBatchItem(a, b batchItem) int {
	return cmp.Or(
		cmp.Compare(a.order, b.order),
		cmp.Compare(a.keyRank, b.keyRank),
		cmp.Compare(a.seq, b.seq),
	)
}

func boxesOverlap(a, b [4]int32) bool {
	return a[0] < b[2] && a[2] > b[0] && a[1] < b[3] && a[3] > b[1]
}

func rectHasNaN(r [4]float32) bool {
	return math.IsNaN(float64(r[0])) || math.IsNaN(float64(r[1])) ||
		math.IsNaN(float64(r[2])) || math.IsNaN(float64(r[3]))
}

func rectBoundsAndBarrier(rect [4]float32) (x0, y0, x1, y1 float64, barrier bool) {
	x0, y0 = float64(rect[0]), float64(rect[1])
	x1, y1 = x0+float64(rect[2]), y0+float64(rect[3])
	barrier = !boxCoordsSafe(x0, y0, x1, y1)
	return x0, y0, x1, y1, barrier
}

func boxHasNaN(b clipBox) bool {
	return math.IsNaN(b.x0) || math.IsNaN(b.y0) || math.IsNaN(b.x1) || math.IsNaN(b.y1)
}

func boxCoordsSafe(x0, y0, x1, y1 float64) bool {
	return !math.IsNaN(x0) && !math.IsNaN(y0) && !math.IsNaN(x1) && !math.IsNaN(y1) &&
		!math.IsInf(x0, 0) && !math.IsInf(y0, 0) && !math.IsInf(x1, 0) && !math.IsInf(y1, 0) &&
		math.Abs(x0) <= maxSafeBatchCoord && math.Abs(y0) <= maxSafeBatchCoord &&
		math.Abs(x1) <= maxSafeBatchCoord && math.Abs(y1) <= maxSafeBatchCoord
}

func floatCoordSlack(rawBox [4]float64, extraSlack float64, targetW, targetH int) float64 {
	big := max(math.Abs(rawBox[0]), math.Abs(rawBox[1]), math.Abs(rawBox[2]), math.Abs(rawBox[3]), float64(targetW), float64(targetH), 1)
	return 8*ulp32(big) + extraSlack
}

func (c *Context) targetSize(t *drawTarget, width, height int) (int, int) {
	if t.pass > 0 {
		pg := &c.pages[t.pass-1]
		return pg.width, pg.height
	}
	return width, height
}

// clipForBatch resolves the active clip mask chain for a draw using the same
// float32 error slack and conservative barrier invariants as clampBoxToPixels.
func (c *Context) clipForBatch(t *drawTarget, b clipBox, extraSlack float64, barrier bool, width, height int) (float32, bool) {
	// Keep the full mask on unsafe geometry in both modes. The quad
	// shader may shorten oversized fills only when there is no mask.
	if disableBatching && !barrier {
		return c.clipFor(t, b)
	}
	if barrier {
		if t.physScissor[2] == 0 || t.physScissor[3] == 0 {
			return 0, false
		}
		if t.clip.n == 0 {
			return -1, true
		}
		if !disableClipSkip && c.hasEmptyClip(&t.clip) {
			return 0, false
		}
		all := uint64(1)<<t.clip.n - 1
		if all == t.clip.lastKeep {
			return t.clip.lastIndex, true
		}
		idx := c.clipChain(t, all)
		t.clip.lastKeep, t.clip.lastIndex = all, idx
		return idx, true
	}
	if boxHasNaN(b) {
		return 0, false
	}
	tw, th := c.targetSize(t, width, height)
	slack := floatCoordSlack([4]float64{b.x0, b.y0, b.x1, b.y1}, extraSlack, tw, th)
	return c.clipFor(t, clipBox{b.x0 - slack, b.y0 - slack, b.x1 + slack, b.y1 + slack})
}

// clampBoxToPixels expands rawBox by a conservative float32 error slack in
// float64, checks whether it lies strictly inside physScissor before clamping,
// and clamps to the intersection of physScissor and [0, targetW)x[0, targetH)
// before converting to int32.
func clampBoxToPixels(rawBox [4]float64, extraSlack float64, physScissor [4]uint32, targetW, targetH int) (pixBox [4]int32, insideScissor, ok bool) {
	if physScissor[2] == 0 || physScissor[3] == 0 || targetW <= 0 || targetH <= 0 {
		return [4]int32{}, false, false
	}
	slack := 1.0/64 + floatCoordSlack(rawBox, extraSlack, targetW, targetH)
	x0 := rawBox[0] - slack
	y0 := rawBox[1] - slack
	x1 := rawBox[2] + slack
	y1 := rawBox[3] + slack
	if math.IsNaN(x0) || math.IsNaN(y0) || math.IsNaN(x1) || math.IsNaN(y1) || !(x0 < x1 && y0 < y1) {
		return [4]int32{}, false, false
	}

	sx0, sy0 := float64(physScissor[0]), float64(physScissor[1])
	sx1, sy1 := sx0+float64(physScissor[2]), sy0+float64(physScissor[3])
	insideScissor = math.Floor(x0) >= sx0 && math.Floor(y0) >= sy0 && math.Ceil(x1) <= sx1 && math.Ceil(y1) <= sy1

	cx0 := max(x0, sx0, 0)
	cy0 := max(y0, sy0, 0)
	cx1 := min(x1, sx1, float64(targetW))
	cy1 := min(y1, sy1, float64(targetH))
	if !(cx0 < cx1 && cy0 < cy1) {
		return [4]int32{}, false, false
	}
	ix0, iy0 := int32(math.Floor(cx0)), int32(math.Floor(cy0))
	ix1, iy1 := int32(math.Ceil(cx1)), int32(math.Ceil(cy1))
	if !(ix0 < ix1 && iy0 < iy1) {
		return [4]int32{}, false, false
	}
	return [4]int32{ix0, iy0, ix1, iy1}, insideScissor, true
}
