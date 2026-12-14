package paint

import (
	"image"
	"math"
	"unsafe"
)

const (
	// derivedCacheSets and derivedCacheWays form a fixed 64x4 set-associative
	// table (256 slots) per window, keeping memory bounded while avoiding
	// thrashing across typical multi-chart dashboards.
	derivedCacheSets = 64
	derivedCacheWays = 4

	// derivedCacheDefaultMinVerbs sets the minimum command count before a path
	// uses PathDerivedCache. Calibrated by BenchmarkDerivedCacheCrossover: at N=48,
	// a warm hit drops Bounds+Key from ~382 ns to ~27 ns (14x speedup), breaking
	// even on a single reuse while excluding short paths and covering 60-pt sparklines.
	derivedCacheDefaultMinVerbs = 48

	// Numerical equivalence domain constants:
	// coordinates and required stroke outsets lie on the 2^-32 grid with
	// magnitudes <= 2^18 so scaled addition/subtraction around 1/64 px
	// quantization is exact in IEEE-754 float64.
	derivedCacheGridScale = float64(1 << 32)
	derivedCacheMaxCoord  = float64(1 << 18)
)

const (
	derivedQualEmpty uint8 = iota
	derivedQualOK
	derivedQualDisqualified
)

type derivedPathSlot struct {
	id   uint64
	used uint64

	rawLoX float64
	rawLoY float64
	rawHiX float64
	rawHiY float64

	h0      uint64
	h1      uint64
	relMinX int32
	relMinY int32
	relW    int32
	relH    int32

	scale     uint8
	qual      uint8
	hasBounds bool
	hasHash   bool
}

func (s *derivedPathSlot) matchesRel(rel image.Rectangle) bool {
	return int(s.relMinX) == rel.Min.X &&
		int(s.relMinY) == rel.Min.Y &&
		int(s.relW) == rel.Dx() &&
		int(s.relH) == rel.Dy()
}

func (s *derivedPathSlot) setRel(rel image.Rectangle) {
	s.relMinX = int32(rel.Min.X)
	s.relMinY = int32(rel.Min.Y)
	s.relW = int32(rel.Dx())
	s.relH = int32(rel.Dy())
}

// DerivedCacheStats reports counters and residency metrics for PathDerivedCache.
type DerivedCacheStats struct {
	BoundsHits      uint64
	BoundsMisses    uint64
	BoundsFallbacks uint64
	KeyHits         uint64
	KeyMisses       uint64
	KeyFallbacks    uint64
	CommandScans    uint64
	Disqualified    uint64
	Evictions       uint64
	ActiveSlots     int
	CapacitySlots   int
	Bytes           int
}

// PathDerivedCache is a bounded, pointer-free, per-window cache of derived
// unexpanded local path bounds and intermediate command-loop hash states for
// immutable paths. All methods must be called on the cache's owning goroutine.
type PathDerivedCache struct {
	sets      [derivedCacheSets][derivedCacheWays]derivedPathSlot
	accessSeq uint64
	minVerbs  int
	disabled  bool

	stats DerivedCacheStats
}

// NewPathDerivedCache allocates a fresh fixed-capacity derived metadata cache.
func NewPathDerivedCache() *PathDerivedCache {
	return &PathDerivedCache{}
}

// DefaultDerivedMinVerbs returns the default minimum command count required
// before a path uses PathDerivedCache.
func DefaultDerivedMinVerbs() int {
	return derivedCacheDefaultMinVerbs
}

// Capacity returns the fixed total slot capacity of PathDerivedCache.
func (c *PathDerivedCache) Capacity() int {
	return derivedCacheSets * derivedCacheWays
}

// Bytes returns the fixed struct footprint in bytes.
func (c *PathDerivedCache) Bytes() int {
	if c == nil {
		return 0
	}
	return int(unsafe.Sizeof(*c))
}

// SetDisabled toggles derived cache lookups and writes without clearing the
// disabled state across Reset calls.
func (c *PathDerivedCache) SetDisabled(disabled bool) {
	if c != nil {
		c.disabled = disabled
	}
}

// Disabled reports whether derived cache lookups and writes are disabled.
func (c *PathDerivedCache) Disabled() bool {
	return c != nil && c.disabled
}

// SetMinVerbs overrides the minimum path command count threshold for tests;
// passing <= 0 restores the default threshold.
func (c *PathDerivedCache) SetMinVerbs(n int) {
	if c != nil {
		c.minVerbs = n
	}
}

func (c *PathDerivedCache) threshold() int {
	if c != nil && c.minVerbs > 0 {
		return c.minVerbs
	}
	return derivedCacheDefaultMinVerbs
}

// Reset clears all cached entries and counters while keeping configuration flags.
func (c *PathDerivedCache) Reset() {
	if c == nil {
		return
	}
	clear(c.sets[:])
	c.accessSeq = 0
	c.stats = DerivedCacheStats{}
}

// Stats returns a snapshot of the cache's counters and residency metrics.
func (c *PathDerivedCache) Stats() DerivedCacheStats {
	if c == nil {
		return DerivedCacheStats{}
	}
	st := c.stats
	st.CapacitySlots = derivedCacheSets * derivedCacheWays
	st.Bytes = c.Bytes()
	active := 0
	for s := range c.sets {
		for w := range c.sets[s] {
			if c.sets[s][w].qual != derivedQualEmpty {
				active++
			}
		}
	}
	st.ActiveSlots = active
	return st
}

func derivedSetIndex(id uint64, scaleTag uint8) int {
	return int((id ^ uint64(scaleTag-1)*32) & (derivedCacheSets - 1))
}

func (c *PathDerivedCache) lookup(id uint64, scaleTag uint8) (*derivedPathSlot, bool) {
	set := &c.sets[derivedSetIndex(id, scaleTag)]
	for i := range set {
		sl := &set[i]
		if sl.qual != derivedQualEmpty && sl.id == id && sl.scale == scaleTag {
			c.accessSeq++
			sl.used = c.accessSeq
			return sl, true
		}
	}
	return nil, false
}

func (c *PathDerivedCache) allocSlot(id uint64, scaleTag uint8) *derivedPathSlot {
	set := &c.sets[derivedSetIndex(id, scaleTag)]
	emptyIdx := -1
	victimIdx := 0
	minUsed := ^uint64(0)
	for i := range set {
		sl := &set[i]
		if sl.qual == derivedQualEmpty {
			if emptyIdx < 0 {
				emptyIdx = i
			}
			continue
		}
		if sl.id == id && sl.scale == scaleTag {
			c.accessSeq++
			sl.used = c.accessSeq
			return sl
		}
		if sl.used < minUsed {
			minUsed = sl.used
			victimIdx = i
		}
	}
	idx := emptyIdx
	if idx < 0 {
		idx = victimIdx
		c.stats.Evictions++
	}
	c.accessSeq++
	sl := &set[idx]
	*sl = derivedPathSlot{
		id:    id,
		scale: scaleTag,
		used:  c.accessSeq,
	}
	return sl
}

func (c *PathDerivedCache) recordBounds(existing *derivedPathSlot, id uint64, scaleTag uint8, qual uint8, rawLo, rawHi Pt) {
	sl := existing
	if sl == nil {
		sl = c.allocSlot(id, scaleTag)
	}
	if qual == derivedQualDisqualified {
		if sl.qual != derivedQualDisqualified {
			c.stats.Disqualified++
		}
		sl.qual = derivedQualDisqualified
		sl.hasBounds = false
		sl.hasHash = false
		return
	}
	sl.qual = derivedQualOK
	sl.rawLoX, sl.rawLoY = rawLo.X, rawLo.Y
	sl.rawHiX, sl.rawHiY = rawHi.X, rawHi.Y
	sl.hasBounds = true
}

func (c *PathDerivedCache) recordHash(existing *derivedPathSlot, id uint64, scaleTag uint8, qual uint8, h0, h1 uint64, rel image.Rectangle) {
	sl := existing
	if sl == nil {
		sl = c.allocSlot(id, scaleTag)
	}
	if qual == derivedQualDisqualified {
		if sl.qual != derivedQualDisqualified {
			c.stats.Disqualified++
		}
		sl.qual = derivedQualDisqualified
		sl.hasBounds = false
		sl.hasHash = false
		return
	}
	sl.qual = derivedQualOK
	sl.h0 = h0
	sl.h1 = h1
	sl.setRel(rel)
	sl.hasHash = true
}

func onGrid2Neg32(v float64) bool {
	if !finite(v) {
		return false
	}
	g := v * derivedCacheGridScale
	return finite(g) && math.Trunc(g) == g
}

func coordInSafeGrid(orig, scaled float64) bool {
	if !finite(orig) || !finite(scaled) {
		return false
	}
	if math.Abs(orig) > derivedCacheMaxCoord || math.Abs(scaled) > derivedCacheMaxCoord {
		return false
	}
	return onGrid2Neg32(scaled)
}

func isSafeIntCoord(v float64) bool {
	return finite(v) && math.Trunc(v) == v && math.Abs(v) <= derivedCacheMaxCoord
}

func fitsInt32(v int) bool {
	return v >= math.MinInt32 && v <= math.MaxInt32
}

// NoteFallback records an external fallback (such as an active rounded Scene clip
// mask in the ui painter) together with the command scan cost of path.
func (c *PathDerivedCache) NoteFallback(path *Path, bounds, hash bool) {
	if c == nil || c.disabled || path == nil || len(path.verbs) < c.threshold() {
		return
	}
	if bounds {
		c.stats.BoundsFallbacks++
		c.stats.CommandScans += uint64(len(path.verbs))
	}
	if hash {
		c.stats.KeyFallbacks++
		c.stats.CommandScans += uint64(len(path.verbs))
	}
}
