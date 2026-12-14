// Ported from Taffy (MIT), commit 0064bd5, src/style/alignment.rs and
// src/compute/common/alignment.rs.

package layout

// AlignmentSafety is the CSS overflow-position modifier of an alignment
// value (`safe` / `unsafe`).
type AlignmentSafety uint8

const (
	// SafetyDefault is the default overflow behaviour (no modifier).
	SafetyDefault AlignmentSafety = iota
	// SafetyUnsafe keeps the requested alignment even if content overflows.
	SafetyUnsafe
	// SafetySafe falls back to start alignment if content would overflow.
	SafetySafe
)

// Alignment values pack a keyword in the low bits and an [AlignmentSafety]
// above alignSafetyShift.
const (
	alignKeywordMask = 0x0f
	alignSafetyShift = 4
)

// AlignItems is the CSS `align-items` value of a flex container. The zero
// value is `normal`. Use [AlignItems.Safe] / [AlignItems.Unsafe] to add an
// overflow-position modifier.
type AlignItems uint8

const (
	AlignItemsNormal AlignItems = iota
	AlignItemsStart
	AlignItemsEnd
	AlignItemsFlexStart
	AlignItemsFlexEnd
	AlignItemsSelfStart
	AlignItemsSelfEnd
	AlignItemsCenter
	AlignItemsBaseline
	AlignItemsStretch
)

// Safe returns a with the `safe` modifier.
func (a AlignItems) Safe() AlignItems { return a.keyword() | AlignItems(SafetySafe)<<alignSafetyShift }

// Unsafe returns a with the `unsafe` modifier.
func (a AlignItems) Unsafe() AlignItems {
	return a.keyword() | AlignItems(SafetyUnsafe)<<alignSafetyShift
}

// Safety returns the overflow-position modifier of a.
func (a AlignItems) Safety() AlignmentSafety { return AlignmentSafety(a >> alignSafetyShift) }

func (a AlignItems) keyword() AlignItems { return a & alignKeywordMask }
func (a AlignItems) isSafe() bool        { return a.Safety() == SafetySafe }

func (a AlignItems) valid() bool {
	return a.keyword() <= AlignItemsStretch && a.Safety() <= SafetySafe
}

func (a AlignItems) withKeyword(k AlignItems) AlignItems {
	return k.keyword() | a&^alignKeywordMask
}

// resolveSelfRelative resolves `self-start`/`self-end` against the item's
// and container's directions.
func (a AlignItems) resolveSelfRelative(itemDirection, containerDirection Direction, axisIsInline bool) AlignItems {
	flip := axisIsInline && itemDirection != containerDirection
	switch a.keyword() {
	case AlignItemsSelfStart:
		if flip {
			return a.withKeyword(AlignItemsEnd)
		}
		return a.withKeyword(AlignItemsStart)
	case AlignItemsSelfEnd:
		if flip {
			return a.withKeyword(AlignItemsStart)
		}
		return a.withKeyword(AlignItemsEnd)
	}
	return a
}

// AlignSelf is the CSS `align-self` value of a flex item. The zero value is
// `auto` (use the container's [AlignItems]).
type AlignSelf uint8

const (
	AlignSelfAuto AlignSelf = iota
	AlignSelfNormal
	AlignSelfStart
	AlignSelfEnd
	AlignSelfFlexStart
	AlignSelfFlexEnd
	AlignSelfSelfStart
	AlignSelfSelfEnd
	AlignSelfCenter
	AlignSelfBaseline
	AlignSelfStretch
)

// Safe returns a with the `safe` modifier.
func (a AlignSelf) Safe() AlignSelf {
	return a&alignKeywordMask | AlignSelf(SafetySafe)<<alignSafetyShift
}

// Unsafe returns a with the `unsafe` modifier.
func (a AlignSelf) Unsafe() AlignSelf {
	return a&alignKeywordMask | AlignSelf(SafetyUnsafe)<<alignSafetyShift
}

// Safety returns the overflow-position modifier of a.
func (a AlignSelf) Safety() AlignmentSafety { return AlignmentSafety(a >> alignSafetyShift) }

func (a AlignSelf) valid() bool {
	return a&alignKeywordMask <= AlignSelfStretch && a.Safety() <= SafetySafe
}

// resolve returns the AlignItems equivalent of a, or fallback for `auto`
// (Taffy: `align_self().unwrap_or(fallback)`).
func (a AlignSelf) resolve(fallback AlignItems) AlignItems {
	k := a & alignKeywordMask
	if k == AlignSelfAuto {
		return fallback
	}
	return AlignItems(k-1) | AlignItems(a&^alignKeywordMask)
}

// AlignContent is the CSS `align-content` value of a multi-line flex
// container. The zero value is `normal`.
type AlignContent uint8

const (
	AlignContentNormal AlignContent = iota
	AlignContentStart
	AlignContentEnd
	AlignContentFlexStart
	AlignContentFlexEnd
	AlignContentCenter
	AlignContentStretch
	AlignContentSpaceBetween
	AlignContentSpaceEvenly
	AlignContentSpaceAround
)

// JustifyContent is the CSS `justify-content` value. It shares its
// representation with [AlignContent]. The zero value is `normal`.
type JustifyContent = AlignContent

const (
	JustifyContentNormal       = AlignContentNormal
	JustifyContentStart        = AlignContentStart
	JustifyContentEnd          = AlignContentEnd
	JustifyContentFlexStart    = AlignContentFlexStart
	JustifyContentFlexEnd      = AlignContentFlexEnd
	JustifyContentCenter       = AlignContentCenter
	JustifyContentStretch      = AlignContentStretch
	JustifyContentSpaceBetween = AlignContentSpaceBetween
	JustifyContentSpaceEvenly  = AlignContentSpaceEvenly
	JustifyContentSpaceAround  = AlignContentSpaceAround
)

// Safe returns a with the `safe` modifier.
func (a AlignContent) Safe() AlignContent {
	return a.keyword() | AlignContent(SafetySafe)<<alignSafetyShift
}

// Unsafe returns a with the `unsafe` modifier.
func (a AlignContent) Unsafe() AlignContent {
	return a.keyword() | AlignContent(SafetyUnsafe)<<alignSafetyShift
}

// Safety returns the overflow-position modifier of a.
func (a AlignContent) Safety() AlignmentSafety { return AlignmentSafety(a >> alignSafetyShift) }

func (a AlignContent) keyword() AlignContent { return a & alignKeywordMask }

func (a AlignContent) valid() bool {
	return a.keyword() <= AlignContentSpaceAround && a.Safety() <= SafetySafe
}

// reversed returns the reversed alignment keyword (Start <-> End, FlexStart <-> FlexEnd, Stretch -> End), preserving safety bits.
func (a AlignContent) reversed() AlignContent {
	safety := a &^ AlignContent(alignKeywordMask)
	switch a.keyword() {
	case AlignContentStart:
		return AlignContentEnd | safety
	case AlignContentEnd:
		return AlignContentStart | safety
	case AlignContentFlexStart:
		return AlignContentFlexEnd | safety
	case AlignContentFlexEnd:
		return AlignContentFlexStart | safety
	case AlignContentStretch:
		return AlignContentEnd | safety
	default:
		return a
	}
}

// childFirstBaseline returns the first baseline of a child box as used for
// baseline alignment, given the baseline it reported, its border-box height
// and its vertical overflow. Scroll containers clamp their baseline to their
// border box and synthesize one from the bottom edge if they have none.
func childFirstBaseline(firstBaseline optF32, height float32, overflowY Overflow) optF32 {
	if overflowY.isScrollContainer() {
		return some(f32Max(f32Min(firstBaseline.unwrapOr(height), height), 0))
	}
	return firstBaseline
}

// resolveSelfAlignmentSafety resolves the safe fallback of a self-alignment
// value: a safe alignment of an overflowing subject becomes Start.
func resolveSelfAlignmentSafety(alignment AlignItems, overflows bool) AlignItems {
	if alignment.isSafe() && overflows {
		return AlignItemsStart
	}
	return alignment.keyword()
}

// applyAlignmentFallback resolves spec-defined fallbacks for a content
// distribution value and returns the bare keyword to use. Normal must have
// been resolved by the caller (it is otherwise treated as stretch).
// See https://github.com/w3c/csswg-drafts/issues/10154.
func applyAlignmentFallback(freeSpace float32, numItems int, alignmentMode AlignContent) AlignContent {
	keyword := alignmentMode.keyword()
	if keyword == AlignContentNormal {
		keyword = AlignContentStretch
	}
	isSafe := alignmentMode.Safety() == SafetySafe

	// 1. With a single item, or when the items overflow, distributed keywords
	// fall back to a positional keyword and gain implicit safe semantics.
	if numItems <= 1 || freeSpace <= 0 {
		switch keyword {
		case AlignContentStretch, AlignContentSpaceBetween:
			keyword, isSafe = AlignContentFlexStart, true
		case AlignContentSpaceAround, AlignContentSpaceEvenly:
			keyword, isSafe = AlignContentCenter, true
		}
	}

	// 2. Safe alignment falls back to Start when the subject overflows.
	if freeSpace <= 0 && isSafe {
		keyword = AlignContentStart
	}
	return keyword
}

// computeAlignmentOffset is the generic alignment function used for both
// align-content and justify-content.
func computeAlignmentOffset(freeSpace float32, numItems int, gap float32, alignmentMode AlignContent, layoutIsFlexReversed bool, isFirst bool) float32 {
	if isFirst {
		switch alignmentMode {
		case AlignContentStart:
			return 0
		case AlignContentFlexStart:
			if layoutIsFlexReversed {
				return freeSpace
			}
			return 0
		case AlignContentEnd:
			return freeSpace
		case AlignContentFlexEnd:
			if layoutIsFlexReversed {
				return 0
			}
			return freeSpace
		case AlignContentCenter:
			return freeSpace / 2
		case AlignContentNormal, AlignContentStretch, AlignContentSpaceBetween:
			return 0
		case AlignContentSpaceAround:
			if freeSpace >= 0 {
				return (freeSpace / float32(numItems)) / 2
			}
			return freeSpace / 2
		case AlignContentSpaceEvenly:
			if freeSpace >= 0 {
				return freeSpace / float32(numItems+1)
			}
			return freeSpace / 2
		}
		return 0
	}
	freeSpace = f32Max(freeSpace, 0)
	switch alignmentMode {
	case AlignContentSpaceBetween:
		return gap + freeSpace/float32(numItems-1)
	case AlignContentSpaceAround:
		return gap + freeSpace/float32(numItems)
	case AlignContentSpaceEvenly:
		return gap + freeSpace/float32(numItems+1)
	}
	return gap
}
