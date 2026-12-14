// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/placement.rs.

package layout

import "math"

func advancePosition(pos originZeroLine) originZeroLine {
	if pos == math.MaxInt16 {
		return math.MaxInt16
	}
	return pos + 1
}

func resolveIndefiniteGridSpan(pos originZeroLine, span uint16) line[originZeroLine] {
	p := int32(pos)
	s := int32(span)
	clamp16 := func(v int32) originZeroLine {
		if v < math.MinInt16 {
			return math.MinInt16
		}
		if v > math.MaxInt16 {
			return math.MaxInt16
		}
		return originZeroLine(v)
	}
	return line[originZeroLine]{start: clamp16(p), end: clamp16(p + s)}
}

func placeGridItems(matrix *cellOccupancyMatrix, items []gridItem, placements []itemPlacement, flow GridAutoFlow) {
	primaryAxis := flow.primaryAxis()
	secondaryAxis := primaryAxis.otherAxis()

	// 1. Place children with definite positions in both axes.
	for i := range items {
		p := placements[i]
		if !(ozPlacementLineIsDefinite(p.horizontal) && ozPlacementLineIsDefinite(p.vertical)) {
			continue
		}
		primarySpan := resolveDefiniteGridLines(p.get(primaryAxis))
		secondarySpan := resolveDefiniteGridLines(p.get(secondaryAxis))
		recordGridPlacement(matrix, &items[i], primaryAxis, primarySpan, secondarySpan, cellDefinitelyPlaced)
	}

	// 2. Place remaining children with definite secondary-axis positions.
	for i := range items {
		p := placements[i]
		if !(ozPlacementLineIsDefinite(p.get(secondaryAxis)) && !ozPlacementLineIsDefinite(p.get(primaryAxis))) {
			continue
		}
		primarySpan, secondarySpan := placeDefiniteSecondaryAxisItem(matrix, p, flow)
		recordGridPlacement(matrix, &items[i], primaryAxis, primarySpan, secondarySpan, cellAutoPlaced)
	}

	// 4. Position remaining items (indefinite in secondary axis).
	primaryStartLine := matrix.trackCounts(primaryAxis).implicitStartLine()
	secondaryStartLine := matrix.trackCounts(secondaryAxis).implicitStartLine()
	posPrimary, posSecondary := primaryStartLine, secondaryStartLine
	for i := range items {
		p := placements[i]
		if ozPlacementLineIsDefinite(p.get(secondaryAxis)) {
			continue
		}
		primarySpan, secondarySpan := placeIndefinitelyPositionedItem(matrix, p, flow, posPrimary, posSecondary)
		recordGridPlacement(matrix, &items[i], primaryAxis, primarySpan, secondarySpan, cellAutoPlaced)
		if flow.isDense() {
			posPrimary, posSecondary = primaryStartLine, secondaryStartLine
		} else {
			posPrimary, posSecondary = primarySpan.end, secondarySpan.start
		}
	}
}

func placeDefiniteSecondaryAxisItem(
	matrix *cellOccupancyMatrix,
	p itemPlacement,
	flow GridAutoFlow,
) (line[originZeroLine], line[originZeroLine]) {
	primaryAxis := flow.primaryAxis()
	secondaryAxis := primaryAxis.otherAxis()
	primaryStartLine := matrix.trackCounts(primaryAxis).implicitStartLine()

	secondaryPlacement := resolveDefiniteGridLines(p.get(secondaryAxis))
	startingPos := primaryStartLine
	if !flow.isDense() {
		if cursor, ok := matrix.autoPlacementCursor(primaryAxis, secondaryPlacement.start); ok {
			startingPos = cursor
		}
	}
	primarySpanLen := ozPlacementIndefiniteSpan(p.get(primaryAxis))

	pos := startingPos
	for {
		primaryPlacement := resolveIndefiniteGridSpan(pos, primarySpanLen)
		nextPos, collided := matrix.lineAreaCollisionJump(primaryAxis, primaryPlacement, secondaryPlacement)
		if !collided {
			return primaryPlacement, secondaryPlacement
		}
		pos = nextPos
	}
}

func placeIndefinitelyPositionedItem(
	matrix *cellOccupancyMatrix,
	p itemPlacement,
	flow GridAutoFlow,
	primaryIdx, secondaryIdx originZeroLine,
) (line[originZeroLine], line[originZeroLine]) {
	primaryAxis := flow.primaryAxis()
	secondaryAxis := primaryAxis.otherAxis()

	primaryStyle := p.get(primaryAxis)
	secondaryStyle := p.get(secondaryAxis)

	secondarySpanLen := ozPlacementIndefiniteSpan(secondaryStyle)
	hasDefinitePrimary := ozPlacementLineIsDefinite(primaryStyle)
	primaryStartLine := matrix.trackCounts(primaryAxis).implicitStartLine()
	primaryEndLine := matrix.trackCounts(primaryAxis).implicitEndLine()
	secondaryStartLine := matrix.trackCounts(secondaryAxis).implicitStartLine()

	if hasDefinitePrimary {
		primarySpan := resolveDefiniteGridLines(primaryStyle)
		if flow.isDense() {
			secondaryIdx = secondaryStartLine
		} else if primarySpan.start < primaryIdx {
			secondaryIdx = advancePosition(secondaryIdx)
		}

		for {
			secondarySpan := resolveIndefiniteGridSpan(secondaryIdx, secondarySpanLen)
			nextPos, collided := matrix.lineAreaCollisionJump(secondaryAxis, secondarySpan, primarySpan)
			if !collided {
				return primarySpan, secondarySpan
			}
			secondaryIdx = nextPos
		}
	}

	primarySpanLen := ozPlacementIndefiniteSpan(primaryStyle)
	spansAllPrimaryTracks := int(primarySpanLen) >= matrix.trackCounts(primaryAxis).len()

	for {
		primarySpan := resolveIndefiniteGridSpan(primaryIdx, primarySpanLen)
		secondarySpan := resolveIndefiniteGridSpan(secondaryIdx, secondarySpanLen)

		if primarySpan.end > primaryEndLine {
			if primaryIdx == primaryStartLine {
				return primarySpan, secondarySpan
			}
			secondaryIdx = advancePosition(secondaryIdx)
			primaryIdx = primaryStartLine
			continue
		}

		if spansAllPrimaryTracks {
			nextPos, occupied := matrix.occupiedTrackJump(secondaryAxis, secondarySpan)
			if !occupied {
				return primarySpan, secondarySpan
			}
			secondaryIdx = nextPos
			primaryIdx = primaryStartLine
			continue
		}

		nextPos, collided := matrix.lineAreaCollisionJump(primaryAxis, primarySpan, secondarySpan)
		if !collided {
			return primarySpan, secondarySpan
		}
		primaryIdx = nextPos
	}
}

func clampSpanToLimitedGrid(span line[originZeroLine]) line[originZeroLine] {
	start := span.start
	if start < originZeroLine(minOZLine) {
		start = originZeroLine(minOZLine)
	} else if start > originZeroLine(maxOZLine-1) {
		start = originZeroLine(maxOZLine - 1)
	}
	end := span.end
	if end < start+1 {
		end = start + 1
	} else if end > originZeroLine(maxOZLine) {
		end = originZeroLine(maxOZLine)
	}
	return line[originZeroLine]{start: start, end: end}
}

func recordGridPlacement(
	matrix *cellOccupancyMatrix,
	item *gridItem,
	primaryAxis absoluteAxis,
	primarySpan, secondarySpan line[originZeroLine],
	placementType cellOccupancyState,
) {
	primarySpan = clampSpanToLimitedGrid(primarySpan)
	secondarySpan = clampSpanToLimitedGrid(secondarySpan)
	matrix.markAreaAs(primaryAxis, primarySpan, secondarySpan, placementType)
	if primaryAxis == absoluteAxisHorizontal {
		item.column = primarySpan
		item.row = secondarySpan
	} else {
		item.column = secondarySpan
		item.row = primarySpan
	}
}
