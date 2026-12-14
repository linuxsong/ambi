// Ported from Taffy (MIT), commit 0064bd5, src/tree/cache.rs.

package layout

import (
	"math"
	"math/bits"
)

// cacheSize is the number of measurement cache entries for each node.
const cacheSize = 9

// The cache key is exact: two inputs share a key only if layout reads the
// same values from them. The only input it drops is the available space of an
// axis with a definite known dimension, which neither leaves nor flex
// containers read (a flex container also reads whether the available space
// of its cross axis is definite when its known cross size is not).
//
// Taffy's key at the ported commit is lossy:
//
//   - it matches measurements on the parent's width only, so a node whose
//     size is a percentage of its parent's height could answer with a size
//     computed for another parent height (Taffy accepts this for speed, see
//     DioxusLabs/taffy#911);
//   - it packs the requested axis and the kind of each axis' constraint into
//     sign bits, assuming that sizes are non-negative, but a parent's inner
//     size can be negative (when a scrollbar gutter is wider than the room
//     left for it) and a known dimension of -x encodes like an available
//     space of x;
//   - it drops the available space of an axis with a known dimension that
//     is not definite.
//
// Which entries a node holds depends on the questions earlier layouts asked,
// so a lossy key also made a tree that kept its caches across changes
// disagree with a fresh layout of the same tree.

// nanBits encodes every NaN, that is every none optF32.
const nanBits uint32 = 0x7fc00000

func optionCacheKey(v optF32) uint32 {
	if v.isNone() {
		return nanBits
	}
	return math.Float32bits(float32(v))
}

// cacheKey identifies the question a cached result answers. Floats are
// compared by their bits.
type cacheKey struct {
	knownDimensions Size[uint32] // optionCacheKey of each axis
	parentSize      Size[uint32] // optionCacheKey of each axis
	// The available space of each axis: the zero value if the axis has a
	// definite known dimension, and a zero Value unless it is definite.
	availableValue Size[uint32]
	availableKind  Size[AvailableKind]
	// Normalized such that an axis without a known dimension is true.
	knownDimensionsAreDefinite Size[bool]
	axis                       requestedAxis
}

// answers reports whether a measurement with key k answers the question q.
// A size computed for a single axis may hold garbage in the other one, so
// only a measurement of both axes answers a question about another axis.
func (k cacheKey) answers(q cacheKey) bool {
	if k.axis == requestedAxisBoth {
		k.axis = q.axis
	}
	return k == q
}

func cacheKeyFrom(input *layoutInput) cacheKey {
	return makeCacheKey(input.knownDimensions, input.knownDimensionsAreDefinite, input.parentSize, input.availableSpace, input.axis)
}

func makeCacheKey(kd Size[optF32], definite Size[bool], parentSize Size[optF32], avs Size[AvailableSpace], axis requestedAxis) cacheKey {
	definite.Width = definite.Width || kd.Width.isNone()
	definite.Height = definite.Height || kd.Height.isNone()
	if definite.Width && kd.Width.isSome() {
		avs.Width = AvailableSpace{}
	}
	if definite.Height && kd.Height.isSome() {
		avs.Height = AvailableSpace{}
	}
	if avs.Width.Kind != AvailableDefinite {
		avs.Width.Value = 0
	}
	if avs.Height.Kind != AvailableDefinite {
		avs.Height.Value = 0
	}
	return cacheKey{
		knownDimensions:            Size[uint32]{Width: optionCacheKey(kd.Width), Height: optionCacheKey(kd.Height)},
		parentSize:                 Size[uint32]{Width: optionCacheKey(parentSize.Width), Height: optionCacheKey(parentSize.Height)},
		availableValue:             Size[uint32]{Width: math.Float32bits(avs.Width.Value), Height: math.Float32bits(avs.Height.Value)},
		availableKind:              Size[AvailableKind]{Width: avs.Width.Kind, Height: avs.Height.Kind},
		knownDimensionsAreDefinite: definite,
		axis:                       axis,
	}
}

// cacheMode records the sizing mode all entries of a cache were computed
// with. (Taffy also packs block-layout margin collapsibility here, which is
// always false in this port.)
type cacheMode uint8

const cacheModeInherentSizeBit cacheMode = 0b001

func cacheModeFrom(input *layoutInput) cacheMode {
	if input.sizingMode == sizingModeInherentSize {
		return cacheModeInherentSizeBit
	}
	return 0
}

// Entries keep the full input instead of a key, which is derived from it on
// lookup, so that a node can answer its parent's questions again after its
// content changed (Tree.revalidate).

// cachedInput is a layoutInput packed into 32 bytes instead of 40: the
// available-space kinds sit with the other byte-sized fields.
type cachedInput struct {
	knownDimensions            Size[optF32]
	parentSize                 Size[optF32]
	availableValue             Size[float32]
	availableKind              Size[AvailableKind]
	knownDimensionsAreDefinite Size[bool]
	runMode                    runMode
	sizingMode                 sizingMode
	axis                       requestedAxis
}

func packInput(in *layoutInput) cachedInput {
	return cachedInput{
		knownDimensions:            in.knownDimensions,
		parentSize:                 in.parentSize,
		availableValue:             Size[float32]{Width: in.availableSpace.Width.Value, Height: in.availableSpace.Height.Value},
		availableKind:              Size[AvailableKind]{Width: in.availableSpace.Width.Kind, Height: in.availableSpace.Height.Kind},
		knownDimensionsAreDefinite: in.knownDimensionsAreDefinite,
		runMode:                    in.runMode,
		sizingMode:                 in.sizingMode,
		axis:                       in.axis,
	}
}

func (c *cachedInput) key() cacheKey {
	return makeCacheKey(c.knownDimensions, c.knownDimensionsAreDefinite, c.parentSize, c.availableSpace(), c.axis)
}

func (c *cachedInput) availableSpace() Size[AvailableSpace] {
	return Size[AvailableSpace]{
		Width:  AvailableSpace{Kind: c.availableKind.Width, Value: c.availableValue.Width},
		Height: AvailableSpace{Kind: c.availableKind.Height, Value: c.availableValue.Height},
	}
}

func (c *cachedInput) unpack() layoutInput {
	return layoutInput{
		runMode:                    c.runMode,
		sizingMode:                 c.sizingMode,
		axis:                       c.axis,
		knownDimensions:            c.knownDimensions,
		knownDimensionsAreDefinite: c.knownDimensionsAreDefinite,
		parentSize:                 c.parentSize,
		availableSpace:             c.availableSpace(),
	}
}

type finalCacheEntry struct {
	input cachedInput
	// Parents read only these parts of a final layout; the out-of-flow
	// parts are consumed by the node itself before the result is stored.
	size                   Size[float32]
	scrollableOverflowRect Rect[float32]
	firstBaseline          optF32
	ok                     bool
}

type measureCacheEntry struct {
	input   cachedInput
	content Size[float32]
}

// keyTag hashes the part of a key that a measure entry must match exactly
// (all but the axis), so that most entries are skipped without deriving
// their keys.
func keyTag(key cacheKey) uint16 {
	const m = 0x9e3779b97f4a7c15
	h := (uint64(key.knownDimensions.Width)<<32 | uint64(key.knownDimensions.Height)) * m
	h = (h ^ uint64(key.parentSize.Width)<<32 ^ uint64(key.parentSize.Height)) * m
	h = (h ^ uint64(key.availableValue.Width)<<32 ^ uint64(key.availableValue.Height) ^
		uint64(key.availableKind.Width)<<8 ^ uint64(key.availableKind.Height)) * m
	return uint16(h >> 48)
}

// cache caches the results of sizing a node. The zero value is empty.
type cache struct {
	finalLayoutEntry finalCacheEntry
	measureEntries   [cacheSize]measureCacheEntry
	// validEntries has a bit for each valid measure entry, so that
	// lookups touch only those.
	validEntries uint16
	// measureTags holds keyTag of each valid measure entry's key.
	measureTags [cacheSize]uint16
	// recentlyUsedEntries tracks entries used since the eviction cursor
	// last passed them.
	recentlyUsedEntries uint16
	nextMeasureEntry    uint8
	nonEmpty            bool
	mode                cacheMode
}

// get tries to retrieve a cached result.
func (c *cache) get(input *layoutInput) (layoutOutput, bool) {
	if c.mode != cacheModeFrom(input) {
		return layoutOutput{}, false
	}
	key := cacheKeyFrom(input)
	switch input.runMode {
	case runModePerformLayout:
		if e := &c.finalLayoutEntry; e.ok && e.input.key() == key {
			return outputFromSizes(e.size, e.scrollableOverflowRect, e.firstBaseline), true
		}
	case runModeComputeSize:
		tag := keyTag(key)
		for m := c.validEntries; m != 0; m &= m - 1 {
			i := bits.TrailingZeros16(m)
			if c.measureTags[i] != tag {
				continue
			}
			e := &c.measureEntries[i]
			if e.input.key().answers(key) {
				c.recentlyUsedEntries |= 1 << i
				return outputFromOuterSize(e.content), true
			}
		}
	}
	return layoutOutput{}, false
}

// store stores a computed result. It reports whether an entry for a
// different question was dropped to make room.
func (c *cache) store(input *layoutInput, out layoutOutput) (evicted bool) {
	if input.runMode == runModePerformHiddenLayout {
		return false
	}
	mode := cacheModeFrom(input)
	if c.mode != mode {
		evicted = c.nonEmpty
		c.clear()
		c.mode = mode
	}
	key := cacheKeyFrom(input)
	switch input.runMode {
	case runModePerformLayout:
		c.nonEmpty = true
		evicted = evicted || c.finalLayoutEntry.ok && c.finalLayoutEntry.input.key() != key
		c.finalLayoutEntry = finalCacheEntry{
			ok: true, input: packInput(input),
			size: out.size, scrollableOverflowRect: out.scrollableOverflowRect, firstBaseline: out.firstBaseline,
		}
	case runModeComputeSize:
		c.nonEmpty = true
		tag := keyTag(key)
		for m := c.validEntries; m != 0; m &= m - 1 {
			i := bits.TrailingZeros16(m)
			if e := &c.measureEntries[i]; c.measureTags[i] == tag && e.input.key() == key {
				e.input, e.content = packInput(input), out.size
				c.recentlyUsedEntries |= 1 << i
				return evicted
			}
		}
		for c.recentlyUsedEntries&(1<<c.nextMeasureEntry) != 0 {
			c.recentlyUsedEntries &^= 1 << c.nextMeasureEntry
			c.nextMeasureEntry++
			if c.nextMeasureEntry == cacheSize {
				c.nextMeasureEntry = 0
			}
		}
		i := c.nextMeasureEntry
		evicted = evicted || c.validEntries&(1<<i) != 0
		c.measureEntries[i] = measureCacheEntry{input: packInput(input), content: out.size}
		c.measureTags[i] = tag
		c.validEntries |= 1 << i
		c.recentlyUsedEntries |= 1 << i
		c.nextMeasureEntry++
		if c.nextMeasureEntry == cacheSize {
			c.nextMeasureEntry = 0
		}
	}
	return evicted
}

// dropFinalLayout removes the final layout entry and reports whether there
// was one.
func (c *cache) dropFinalLayout() bool {
	ok := c.finalLayoutEntry.ok
	c.finalLayoutEntry.ok = false
	c.nonEmpty = c.validEntries != 0
	return ok
}

// clear removes all entries (the mode is kept). Invalid entries are not
// zeroed.
func (c *cache) clear() {
	c.finalLayoutEntry.ok = false
	c.validEntries, c.recentlyUsedEntries, c.nextMeasureEntry, c.nonEmpty = 0, 0, 0, false
}
