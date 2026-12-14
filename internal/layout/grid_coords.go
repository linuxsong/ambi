// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/types/coordinates.rs
// and src/compute/grid/types/grid_track_counts.rs.

package layout

// CSS Grid overlarge-grid limits:
// https://www.w3.org/TR/css-grid-1/#overlarge-grids
const (
	maxGridTracks uint16 = 10_000
	minOZLine     int16  = -int16(maxGridTracks)
	maxOZLine     int16  = int16(maxGridTracks)
)

// abstractAxis is the CSS abstract axis (horizontal-tb writing mode: Inline =
// Horizontal, Block = Vertical).
type abstractAxis uint8

const (
	abstractAxisInline abstractAxis = iota
	abstractAxisBlock
)

func (a abstractAxis) other() abstractAxis {
	if a == abstractAxisInline {
		return abstractAxisBlock
	}
	return abstractAxisInline
}

func (a abstractAxis) asAbsNaive() absoluteAxis {
	if a == abstractAxisInline {
		return absoluteAxisHorizontal
	}
	return absoluteAxisVertical
}

// originZeroLine is a normalized grid line coordinate where line 0 is the
// start edge of the explicit grid.
type originZeroLine int16

func clampedOZLine(v int32) originZeroLine {
	if v < int32(minOZLine) {
		return originZeroLine(minOZLine)
	}
	if v > int32(maxOZLine) {
		return originZeroLine(maxOZLine)
	}
	return originZeroLine(v)
}

func gridLineIntoOriginZero(line int16, explicitTrackCount uint16) originZeroLine {
	explicitLineCount := int32(explicitTrackCount) + 1
	var oz int32
	switch {
	case line > 0:
		oz = int32(line) - 1
	case line < 0:
		oz = int32(line) + explicitLineCount
	default:
		panic("grid line of zero is invalid")
	}
	return clampedOZLine(oz)
}

func (o originZeroLine) tryIntoTrackVecIndex(counts trackCounts) (int, bool) {
	if int32(o) < -int32(counts.negativeImplicit) {
		return 0, false
	}
	if int32(o) > int32(counts.explicit)+int32(counts.positiveImplicit) {
		return 0, false
	}
	return 2 * (int(o) + int(counts.negativeImplicit)), true
}

func (o originZeroLine) intoTrackVecIndex(counts trackCounts) int {
	idx, ok := o.tryIntoTrackVecIndex(counts)
	if !ok {
		if o > 0 {
			panic("OriginZero grid line cannot be more than the number of positive grid lines")
		}
		panic("OriginZero grid line cannot be less than the number of negative grid lines")
	}
	return idx
}

func (o originZeroLine) impliedNegativeImplicitTracks() uint16 {
	if o < 0 {
		return uint16(-int32(o))
	}
	return 0
}

func (o originZeroLine) impliedPositiveImplicitTracks(explicitTrackCount uint16) uint16 {
	if int32(o) > int32(explicitTrackCount) {
		return uint16(int32(o) - int32(explicitTrackCount))
	}
	return 0
}

func ozLineSpan(l line[originZeroLine]) uint16 {
	if l.end > l.start {
		return uint16(l.end - l.start)
	}
	return 0
}

type ozPlacementKind uint8

const (
	ozPlacementAuto ozPlacementKind = iota
	ozPlacementLine
	ozPlacementSpan
)

type originZeroGridPlacement struct {
	kind ozPlacementKind
	line originZeroLine
	span uint16
}

func (p GridPlacement) intoOriginZero(explicitTrackCount uint16) originZeroGridPlacement {
	switch p.Kind {
	case GridPlacementKindAuto:
		return originZeroGridPlacement{kind: ozPlacementAuto}
	case GridPlacementKindSpan:
		span := p.Span
		if span < 1 {
			span = 1
		} else if span > maxGridTracks {
			span = maxGridTracks
		}
		return originZeroGridPlacement{kind: ozPlacementSpan, span: span}
	case GridPlacementKindLine:
		if p.Line == 0 {
			return originZeroGridPlacement{kind: ozPlacementAuto}
		}
		return originZeroGridPlacement{
			kind: ozPlacementLine,
			line: gridLineIntoOriginZero(p.Line, explicitTrackCount),
		}
	default:
		return originZeroGridPlacement{kind: ozPlacementAuto}
	}
}

func lineIntoOriginZero(l Line[GridPlacement], explicitTrackCount uint16) line[originZeroGridPlacement] {
	return line[originZeroGridPlacement]{
		start: l.Start.intoOriginZero(explicitTrackCount),
		end:   l.End.intoOriginZero(explicitTrackCount),
	}
}

func ozPlacementLineIsDefinite(l line[originZeroGridPlacement]) bool {
	return l.start.kind == ozPlacementLine || l.end.kind == ozPlacementLine
}

func ozPlacementIndefiniteSpan(l line[originZeroGridPlacement]) uint16 {
	if l.start.kind == ozPlacementSpan {
		return l.start.span
	}
	if l.end.kind == ozPlacementSpan {
		return l.end.span
	}
	return 1
}

func resolveDefiniteGridLines(l line[originZeroGridPlacement]) line[originZeroLine] {
	switch {
	case l.start.kind == ozPlacementLine && l.end.kind == ozPlacementLine:
		if l.start.line == l.end.line {
			return line[originZeroLine]{start: l.start.line, end: l.start.line + 1}
		}
		if l.start.line < l.end.line {
			return line[originZeroLine]{start: l.start.line, end: l.end.line}
		}
		return line[originZeroLine]{start: l.end.line, end: l.start.line}
	case l.start.kind == ozPlacementLine && l.end.kind == ozPlacementSpan:
		return line[originZeroLine]{start: l.start.line, end: l.start.line + originZeroLine(l.end.span)}
	case l.start.kind == ozPlacementLine && l.end.kind == ozPlacementAuto:
		return line[originZeroLine]{start: l.start.line, end: l.start.line + 1}
	case l.start.kind == ozPlacementSpan && l.end.kind == ozPlacementLine:
		return line[originZeroLine]{start: l.end.line - originZeroLine(l.start.span), end: l.end.line}
	case l.start.kind == ozPlacementAuto && l.end.kind == ozPlacementLine:
		return line[originZeroLine]{start: l.end.line - 1, end: l.end.line}
	default:
		panic("resolveDefiniteGridLines called on indefinite placement")
	}
}

type optOZLine struct {
	val originZeroLine
	ok  bool
}

func resolveAbsolutelyPositionedGridTracks(l line[originZeroGridPlacement]) line[optOZLine] {
	switch {
	case l.start.kind == ozPlacementLine && l.end.kind == ozPlacementLine:
		if l.start.line == l.end.line {
			return line[optOZLine]{
				start: optOZLine{val: l.start.line, ok: true},
				end:   optOZLine{val: l.start.line + 1, ok: true},
			}
		}
		if l.start.line < l.end.line {
			return line[optOZLine]{
				start: optOZLine{val: l.start.line, ok: true},
				end:   optOZLine{val: l.end.line, ok: true},
			}
		}
		return line[optOZLine]{
			start: optOZLine{val: l.end.line, ok: true},
			end:   optOZLine{val: l.start.line, ok: true},
		}
	case l.start.kind == ozPlacementLine && l.end.kind == ozPlacementSpan:
		return line[optOZLine]{
			start: optOZLine{val: l.start.line, ok: true},
			end:   optOZLine{val: l.start.line + originZeroLine(l.end.span), ok: true},
		}
	case l.start.kind == ozPlacementLine && l.end.kind == ozPlacementAuto:
		return line[optOZLine]{start: optOZLine{val: l.start.line, ok: true}}
	case l.start.kind == ozPlacementSpan && l.end.kind == ozPlacementLine:
		return line[optOZLine]{
			start: optOZLine{val: l.end.line - originZeroLine(l.start.span), ok: true},
			end:   optOZLine{val: l.end.line, ok: true},
		}
	case l.start.kind == ozPlacementAuto && l.end.kind == ozPlacementLine:
		return line[optOZLine]{end: optOZLine{val: l.end.line, ok: true}}
	default:
		return line[optOZLine]{}
	}
}

// trackCounts stores the number of negative implicit, explicit and positive
// implicit tracks along a single grid axis.
type trackCounts struct {
	negativeImplicit uint16
	explicit         uint16
	positiveImplicit uint16
}

func (c trackCounts) len() int {
	return int(c.negativeImplicit) + int(c.explicit) + int(c.positiveImplicit)
}

func (c trackCounts) implicitStartLine() originZeroLine {
	return originZeroLine(-int16(c.negativeImplicit))
}

func (c trackCounts) implicitEndLine() originZeroLine {
	return originZeroLine(int16(c.explicit + c.positiveImplicit))
}

func (c trackCounts) ozLineToNextTrack(index originZeroLine) int16 {
	return int16(index) + int16(c.negativeImplicit)
}

func (c trackCounts) ozLineRangeToTrackRange(input line[originZeroLine]) (int16, int16) {
	return c.ozLineToNextTrack(input.start), c.ozLineToNextTrack(input.end)
}

func (c trackCounts) trackToPrevOZLine(index uint16) originZeroLine {
	return originZeroLine(int16(index) - int16(c.negativeImplicit))
}
