package core

import (
	"math"
	"math/bits"
	"slices"
	"sort"
	"unsafe"
)

const (
	maxVariableExtentItems = 1_000_000
	maxVirtualWindowRows   = 4096
	maxVirtualOverscan     = 64
	extentBlockSize        = 64
	extentBlockShift       = 6
	extentBlockMask        = extentBlockSize - 1
)

// sanitizeExtent clamps negative, NaN, and infinite extents to zero.
func sanitizeExtent(raw float32) float32 {
	if raw <= 0 || math.IsNaN(float64(raw)) || math.IsInf(float64(raw), 0) {
		return 0
	}
	return raw
}

// blockedExtentIndex stores sanitized per-item extents with 64-item block
// prefix sums and a 1-bit-per-block positive bitmap. For N = 1,000,000 items,
// a single instance occupies 4,126,968 B (3.94 MiB), keeping a single-container
// double-buffered rebuild peak at 7.87 MiB << 12 MiB.
type blockedExtentIndex struct {
	extents     []float32
	blockPrefix []float64
	blockHasPos []uint64
}

func (b *blockedExtentIndex) reset() {
	b.extents = nil
	b.blockPrefix = nil
	b.blockHasPos = nil
}

func (b *blockedExtentIndex) len() int {
	return len(b.extents)
}

func (b *blockedExtentIndex) backingBytes() int64 {
	return int64(cap(b.extents))*int64(unsafe.Sizeof(float32(0))) +
		int64(cap(b.blockPrefix))*int64(unsafe.Sizeof(float64(0))) +
		int64(cap(b.blockHasPos))*int64(unsafe.Sizeof(uint64(0)))
}

func (b *blockedExtentIndex) rebuild(count int, extentAt func(int) float32) {
	if count <= 0 || extentAt == nil {
		b.reset()
		return
	}
	numBlocks := (count + extentBlockSize - 1) >> extentBlockShift
	prefixNeed := numBlocks + 1
	wordNeed := (numBlocks + 63) >> 6

	if cap(b.extents) >= count && cap(b.extents) <= max(64, 4*count) {
		b.extents = b.extents[:count]
	} else {
		b.extents = make([]float32, count)
	}
	if cap(b.blockPrefix) >= prefixNeed && cap(b.blockPrefix) <= max(64, 4*prefixNeed) {
		b.blockPrefix = b.blockPrefix[:prefixNeed]
	} else {
		b.blockPrefix = make([]float64, prefixNeed)
	}
	if cap(b.blockHasPos) >= wordNeed && cap(b.blockHasPos) <= max(64, 4*wordNeed) {
		b.blockHasPos = b.blockHasPos[:wordNeed]
		clear(b.blockHasPos)
	} else {
		b.blockHasPos = make([]uint64, wordNeed)
	}

	b.blockPrefix[0] = 0
	var running float64
	for blk := range numBlocks {
		start := blk << extentBlockShift
		end := min(start+extentBlockSize, count)
		var localSum float64
		hasPos := false
		for idx := start; idx < end; idx++ {
			ext := sanitizeExtent(extentAt(idx))
			b.extents[idx] = ext
			if ext > 0 {
				localSum += float64(ext)
				hasPos = true
			}
		}
		if hasPos {
			b.blockHasPos[blk>>6] |= uint64(1) << (uint(blk) & 63)
		}
		running += localSum
		b.blockPrefix[blk+1] = running
	}
}

func (b *blockedExtentIndex) itemExtent(index int) float32 {
	if index < 0 || index >= len(b.extents) {
		return 0
	}
	return b.extents[index]
}

func (b *blockedExtentIndex) totalExtent() float64 {
	if len(b.blockPrefix) == 0 {
		return 0
	}
	return b.blockPrefix[len(b.blockPrefix)-1]
}

func (b *blockedExtentIndex) itemOffset(index int) float64 {
	if index <= 0 || len(b.extents) == 0 {
		return 0
	}
	if index >= len(b.extents) {
		return b.totalExtent()
	}
	blk := index >> extentBlockShift
	sum := b.blockPrefix[blk]
	start := blk << extentBlockShift
	for idx := start; idx < index; idx++ {
		sum += float64(b.extents[idx])
	}
	return sum
}

func (b *blockedExtentIndex) blockHasPositive(blk int) bool {
	return (b.blockHasPos[blk>>6] & (uint64(1) << (uint(blk) & 63))) != 0
}

func (b *blockedExtentIndex) nextPositiveBlock(startBlk, numBlocks int) int {
	if startBlk >= numBlocks {
		return numBlocks
	}
	wordIdx := startBlk >> 6
	mask := b.blockHasPos[wordIdx] &^ ((uint64(1) << (uint(startBlk) & 63)) - 1)
	for {
		if mask != 0 {
			blk := (wordIdx << 6) + bits.TrailingZeros64(mask)
			if blk >= numBlocks {
				return numBlocks
			}
			return blk
		}
		wordIdx++
		if wordIdx >= len(b.blockHasPos) {
			return numBlocks
		}
		mask = b.blockHasPos[wordIdx]
	}
}

func (b *blockedExtentIndex) prevPositiveBlock(lastBlk int) int {
	if lastBlk < 0 {
		return -1
	}
	wordIdx := lastBlk >> 6
	shift := uint(63 - (lastBlk & 63))
	mask := b.blockHasPos[wordIdx] & (^uint64(0) >> shift)
	for {
		if mask != 0 {
			return (wordIdx << 6) + (63 - bits.LeadingZeros64(mask))
		}
		wordIdx--
		if wordIdx < 0 {
			return -1
		}
		mask = b.blockHasPos[wordIdx]
	}
}

// nextPositiveFrom returns the smallest index >= start with extents[index] > 0,
// or len(b.extents) if none exists.
func (b *blockedExtentIndex) nextPositiveFrom(start int) int {
	count := len(b.extents)
	if start < 0 {
		start = 0
	}
	if start >= count {
		return count
	}
	blk := start >> extentBlockShift
	if b.blockHasPositive(blk) {
		end := min((blk+1)<<extentBlockShift, count)
		for idx := start; idx < end; idx++ {
			if b.extents[idx] > 0 {
				return idx
			}
		}
	}
	numBlocks := len(b.blockPrefix) - 1
	nextBlk := b.nextPositiveBlock(blk+1, numBlocks)
	if nextBlk >= numBlocks {
		return count
	}
	blkStart := nextBlk << extentBlockShift
	blkEnd := min(blkStart+extentBlockSize, count)
	for idx := blkStart; idx < blkEnd; idx++ {
		if b.extents[idx] > 0 {
			return idx
		}
	}
	return count
}

// prevPositiveFrom returns the largest index <= last with extents[index] > 0,
// or -1 if none exists.
func (b *blockedExtentIndex) prevPositiveFrom(last int) int {
	count := len(b.extents)
	if count == 0 {
		return -1
	}
	if last >= count {
		last = count - 1
	}
	if last < 0 {
		return -1
	}
	blk := last >> extentBlockShift
	if b.blockHasPositive(blk) {
		blkStart := blk << extentBlockShift
		for idx := last; idx >= blkStart; idx-- {
			if b.extents[idx] > 0 {
				return idx
			}
		}
	}
	prevBlk := b.prevPositiveBlock(blk - 1)
	if prevBlk < 0 {
		return -1
	}
	blkStart := prevBlk << extentBlockShift
	blkEnd := min(blkStart+extentBlockSize, count)
	for idx := blkEnd - 1; idx >= blkStart; idx-- {
		if b.extents[idx] > 0 {
			return idx
		}
	}
	return -1
}

// firstPositiveAtWithRemain returns the smallest index i with extents[i] > 0
// whose interval [P(i), P(i)+e_i) extends strictly past y, together with its
// exact visible remainder past y (immune to float64 prefix absorption such as
// [1e35, 0x63, 40] at y = 1e35). Returns (len, 0) if none exists.
func (b *blockedExtentIndex) firstPositiveAtWithRemain(y float64) (int, float64) {
	count := len(b.extents)
	if count == 0 {
		return 0, 0
	}
	if y < 0 {
		first := b.nextPositiveFrom(0)
		if first >= count {
			return count, 0
		}
		return first, float64(b.extents[first])
	}
	numBlocks := len(b.blockPrefix) - 1
	blk := sort.Search(numBlocks, func(i int) bool {
		return b.blockPrefix[i+1] >= y
	})
	if blk >= numBlocks {
		return count, 0
	}
	rem := y - b.blockPrefix[blk]
	if rem < 0 {
		rem = 0
	}
	start := blk << extentBlockShift
	end := min(start+extentBlockSize, count)
	for idx := start; idx < end; idx++ {
		ext := float64(b.extents[idx])
		if ext > 0 && rem < ext {
			return idx, ext - rem
		}
		rem -= ext
		if rem < 0 {
			rem = 0
		}
	}
	next := b.nextPositiveFrom(end)
	for next < count {
		ext := float64(b.extents[next])
		if rem < ext {
			return next, ext - rem
		}
		rem -= ext
		next = b.nextPositiveFrom(next + 1)
	}
	return count, 0
}

func (b *blockedExtentIndex) firstPositiveAt(y float64) int {
	idx, _ := b.firstPositiveAtWithRemain(y)
	return idx
}

// tailWindowFromEnd collects positive-extent indices from the end backwards
// until accumulated extent reaches budget or maxRows positive rows are collected.
func (b *blockedExtentIndex) tailWindowFromEnd(budget float64, maxRows int, dst []int) ([]int, bool) {
	out := dst[:0]
	if budget <= 0 || maxRows <= 0 || len(b.extents) == 0 {
		return out, false
	}
	remBudget := budget
	cur := b.prevPositiveFrom(len(b.extents) - 1)
	for cur >= 0 && remBudget > 0 {
		if len(out) >= maxRows {
			slices.Reverse(out)
			return out, true
		}
		out = append(out, cur)
		remBudget -= float64(b.extents[cur])
		cur = b.prevPositiveFrom(cur - 1)
	}
	slices.Reverse(out)
	return out, false
}
