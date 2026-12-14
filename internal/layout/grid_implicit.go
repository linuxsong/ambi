// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/implicit_grid.rs.

package layout

type itemPlacement struct {
	horizontal line[originZeroGridPlacement]
	vertical   line[originZeroGridPlacement]
}

func (p itemPlacement) get(axis absoluteAxis) line[originZeroGridPlacement] {
	if axis == absoluteAxisHorizontal {
		return p.horizontal
	}
	return p.vertical
}

func computeGridSizeEstimate(explicitColCount, explicitRowCount uint16, placements []itemPlacement) (trackCounts, trackCounts) {
	colMin, colMax, colMaxSpan, rowMin, rowMax, rowMaxSpan := getKnownChildPositions(placements)

	negInline := colMin.impliedNegativeImplicitTracks()
	posInline := colMax.impliedPositiveImplicitTracks(explicitColCount)
	negBlock := rowMin.impliedNegativeImplicitTracks()
	posBlock := rowMax.impliedPositiveImplicitTracks(explicitRowCount)

	totInline := negInline + explicitColCount + posInline
	if totInline < colMaxSpan {
		posInline = colMaxSpan - explicitColCount - negInline
	}

	totBlock := negBlock + explicitRowCount + posBlock
	if totBlock < rowMaxSpan {
		posBlock = rowMaxSpan - explicitRowCount - negBlock
	}

	return trackCounts{negativeImplicit: negInline, explicit: explicitColCount, positiveImplicit: posInline},
		trackCounts{negativeImplicit: negBlock, explicit: explicitRowCount, positiveImplicit: posBlock}
}

func getKnownChildPositions(placements []itemPlacement) (colMin, colMax originZeroLine, colMaxSpan uint16, rowMin, rowMax originZeroLine, rowMaxSpan uint16) {
	for _, p := range placements {
		cMin, cMax, cSpan := childMinLineMaxLineSpan(p.horizontal)
		rMin, rMax, rSpan := childMinLineMaxLineSpan(p.vertical)
		if cMin < colMin {
			colMin = cMin
		}
		if cMax > colMax {
			colMax = cMax
		}
		if cSpan > colMaxSpan {
			colMaxSpan = cSpan
		}
		if rMin < rowMin {
			rowMin = rMin
		}
		if rMax > rowMax {
			rowMax = rMax
		}
		if rSpan > rowMaxSpan {
			rowMaxSpan = rSpan
		}
	}
	return colMin, colMax, colMaxSpan, rowMin, rowMax, rowMaxSpan
}

func childMinLineMaxLineSpan(ozLine line[originZeroGridPlacement]) (originZeroLine, originZeroLine, uint16) {
	var minLine originZeroLine
	switch {
	case ozLine.start.kind == ozPlacementLine && ozLine.end.kind == ozPlacementLine:
		if ozLine.start.line <= ozLine.end.line {
			minLine = ozLine.start.line
		} else {
			minLine = ozLine.end.line
		}
	case ozLine.start.kind == ozPlacementLine:
		minLine = ozLine.start.line
	case ozLine.start.kind == ozPlacementAuto && ozLine.end.kind == ozPlacementLine:
		minLine = ozLine.end.line - 1
	case ozLine.start.kind == ozPlacementSpan && ozLine.end.kind == ozPlacementLine:
		minLine = ozLine.end.line - originZeroLine(ozLine.start.span)
	default:
		minLine = 0
	}

	var maxLine originZeroLine
	switch {
	case ozLine.start.kind == ozPlacementLine && ozLine.end.kind == ozPlacementLine:
		if ozLine.start.line == ozLine.end.line {
			maxLine = ozLine.start.line + 1
		} else if ozLine.start.line > ozLine.end.line {
			maxLine = ozLine.start.line
		} else {
			maxLine = ozLine.end.line
		}
	case ozLine.start.kind == ozPlacementLine && ozLine.end.kind == ozPlacementAuto:
		maxLine = ozLine.start.line + 1
	case ozLine.start.kind == ozPlacementLine && ozLine.end.kind == ozPlacementSpan:
		maxLine = ozLine.start.line + originZeroLine(ozLine.end.span)
	case ozLine.end.kind == ozPlacementLine:
		maxLine = ozLine.end.line
	default:
		maxLine = 0
	}

	var span uint16 = 1
	if ozLine.start.kind != ozPlacementLine && ozLine.end.kind != ozPlacementLine {
		span = ozPlacementIndefiniteSpan(ozLine)
	}

	if minLine < originZeroLine(minOZLine) {
		minLine = originZeroLine(minOZLine)
	}
	if maxLine > originZeroLine(maxOZLine) {
		maxLine = originZeroLine(maxOZLine)
	}
	return minLine, maxLine, span
}
