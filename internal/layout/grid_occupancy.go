// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/types/cell_occupancy.rs.

package layout

type cellOccupancyState uint8

const (
	cellUnoccupied cellOccupancyState = iota
	cellDefinitelyPlaced
	cellAutoPlaced
)

type occupiedInterval struct {
	start, end int16
	state      cellOccupancyState
}

func (iv occupiedInterval) overlaps(start, end int16) bool {
	return iv.start < end && iv.end > start
}

// trackIntervals stores a track's occupied cell intervals in OriginZero
// coordinates. Up to 2 intervals sit inline (matching Rust SmallVec<[_; 2]>)
// so common grid rows allocate nothing on the heap.
type trackIntervals struct {
	inline              [2]occupiedInterval
	n                   int
	extra               []occupiedInterval
	autoPlacementCursor optOZLine
}

func (ti *trackIntervals) reset() {
	ti.n = 0
	if ti.extra != nil {
		ti.extra = ti.extra[:0]
	}
	ti.autoPlacementCursor = optOZLine{}
}

func (ti *trackIntervals) isEmpty() bool {
	return ti.n == 0
}

func (ti *trackIntervals) len() int {
	return ti.n
}

func (ti *trackIntervals) slice() []occupiedInterval {
	if ti.extra != nil {
		return ti.extra[:ti.n]
	}
	return ti.inline[:ti.n]
}

func (ti *trackIntervals) lastPtr() *occupiedInterval {
	if ti.n == 0 {
		return nil
	}
	if ti.extra != nil {
		return &ti.extra[ti.n-1]
	}
	return &ti.inline[ti.n-1]
}

func (ti *trackIntervals) push(iv occupiedInterval) {
	if ti.extra == nil {
		if ti.n < len(ti.inline) {
			ti.inline[ti.n] = iv
			ti.n++
			return
		}
		ti.extra = make([]occupiedInterval, ti.n, 4)
		copy(ti.extra, ti.inline[:ti.n])
	}
	ti.extra = append(ti.extra, iv)
	ti.n = len(ti.extra)
}

func (ti *trackIntervals) paint(start, end int16, state cellOccupancyState, scratch *[]occupiedInterval) {
	if start >= end {
		return
	}
	if last := ti.lastPtr(); last == nil {
		ti.push(occupiedInterval{start: start, end: end, state: state})
		return
	} else if last.end <= start {
		if last.state == state && last.end == start {
			last.end = end
		} else {
			ti.push(occupiedInterval{start: start, end: end, state: state})
		}
		return
	}

	cur := ti.slice()
	res := (*scratch)[:0]
	pushMerged := func(iv occupiedInterval) {
		if len(res) > 0 && res[len(res)-1].state == iv.state && res[len(res)-1].end == iv.start {
			res[len(res)-1].end = iv.end
			return
		}
		res = append(res, iv)
	}

	for _, iv := range cur {
		if iv.end <= start {
			res = append(res, iv)
		} else if iv.start < start {
			res = append(res, occupiedInterval{start: iv.start, end: start, state: iv.state})
		}
	}
	pushMerged(occupiedInterval{start: start, end: end, state: state})
	for _, iv := range cur {
		if iv.start >= end {
			pushMerged(iv)
		} else if iv.end > end {
			pushMerged(occupiedInterval{start: end, end: iv.end, state: iv.state})
		}
	}

	ti.n = 0
	if ti.extra != nil {
		ti.extra = ti.extra[:0]
	}
	for _, iv := range res {
		ti.push(iv)
	}
	*scratch = res[:0]
}

func (ti *trackIntervals) collisionExtent(start, end int16) (int16, bool) {
	s := ti.slice()
	for i := len(s) - 1; i >= 0; i-- {
		iv := s[i]
		if iv.end <= start {
			break
		}
		if iv.overlaps(start, end) {
			return iv.end - 1, true
		}
	}
	return 0, false
}

// cellOccupancyMatrix tracks occupied cells during grid placement using sparse
// per-track interval lists in both orientations.
type cellOccupancyMatrix struct {
	columns         trackCounts
	rows            trackCounts
	rowIntervals    []trackIntervals
	columnIntervals []trackIntervals
	paintScratch    []occupiedInterval
}

func (m *cellOccupancyMatrix) init(columns, rows trackCounts) {
	m.columns = columns
	m.rows = rows
	m.rowIntervals = resizeTrackIntervals(m.rowIntervals, rows.len())
	m.columnIntervals = resizeTrackIntervals(m.columnIntervals, columns.len())
}

func resizeTrackIntervals(s []trackIntervals, n int) []trackIntervals {
	if cap(s) < n {
		old := s[:cap(s)]
		s = make([]trackIntervals, n)
		// Preserve any already-allocated extra slices so steady-state reuse stays allocation-free.
		for i := 0; i < len(old) && i < n; i++ {
			s[i].extra = old[i].extra[:0]
		}
		return s
	}
	s = s[:n]
	for i := range s {
		s[i].reset()
	}
	return s
}

func (m *cellOccupancyMatrix) trackLists(axis absoluteAxis) []trackIntervals {
	if axis == absoluteAxisHorizontal {
		return m.columnIntervals
	}
	return m.rowIntervals
}

func (m *cellOccupancyMatrix) trackCounts(axis absoluteAxis) trackCounts {
	if axis == absoluteAxisHorizontal {
		return m.columns
	}
	return m.rows
}

func (m *cellOccupancyMatrix) expandToFitRange(rowSpan, colSpan line[originZeroLine]) {
	reqNegRows := max(-int16(m.rows.negativeImplicit)-int16(rowSpan.start), 0)
	reqPosRows := max(int16(rowSpan.end)-int16(m.rows.implicitEndLine()), 0)
	reqNegCols := max(-int16(m.columns.negativeImplicit)-int16(colSpan.start), 0)
	reqPosCols := max(int16(colSpan.end)-int16(m.columns.implicitEndLine()), 0)

	if reqNegRows > 0 {
		m.rowIntervals = prependEmptyIntervals(m.rowIntervals, int(reqNegRows))
	}
	if reqPosRows > 0 {
		m.rowIntervals = appendEmptyIntervals(m.rowIntervals, int(reqPosRows))
	}
	if reqNegCols > 0 {
		m.columnIntervals = prependEmptyIntervals(m.columnIntervals, int(reqNegCols))
	}
	if reqPosCols > 0 {
		m.columnIntervals = appendEmptyIntervals(m.columnIntervals, int(reqPosCols))
	}

	m.rows.negativeImplicit += uint16(reqNegRows)
	m.rows.positiveImplicit += uint16(reqPosRows)
	m.columns.negativeImplicit += uint16(reqNegCols)
	m.columns.positiveImplicit += uint16(reqPosCols)
}

func prependEmptyIntervals(s []trackIntervals, count int) []trackIntervals {
	oldLen := len(s)
	s = appendEmptyIntervals(s, count)
	copy(s[count:], s[:oldLen])
	for i := 0; i < count; i++ {
		s[i] = trackIntervals{}
	}
	return s
}

func appendEmptyIntervals(s []trackIntervals, count int) []trackIntervals {
	newLen := len(s) + count
	if cap(s) >= newLen {
		tail := s[len(s):newLen]
		for i := range tail {
			tail[i].reset()
		}
		return s[:newLen]
	}
	return append(s, make([]trackIntervals, count)...)
}

func (m *cellOccupancyMatrix) markAreaAs(primaryAxis absoluteAxis, primarySpan, secondarySpan line[originZeroLine], value cellOccupancyState) {
	rowSpan, colSpan := secondarySpan, primarySpan
	if primaryAxis == absoluteAxisVertical {
		rowSpan, colSpan = primarySpan, secondarySpan
	}
	m.expandToFitRange(rowSpan, colSpan)

	if value == cellAutoPlaced && primarySpan.start < primarySpan.end && secondarySpan.start < secondarySpan.end {
		m.advanceAutoPlacementCursor(primaryAxis, secondarySpan.start, primarySpan.end)
	}

	rowStart, rowEnd := m.rows.ozLineRangeToTrackRange(rowSpan)
	colStart, colEnd := m.columns.ozLineRangeToTrackRange(colSpan)
	for r := rowStart; r < rowEnd; r++ {
		m.rowIntervals[r].paint(int16(colSpan.start), int16(colSpan.end), value, &m.paintScratch)
	}
	for c := colStart; c < colEnd; c++ {
		m.columnIntervals[c].paint(int16(rowSpan.start), int16(rowSpan.end), value, &m.paintScratch)
	}
}

func (m *cellOccupancyMatrix) lineAreaCollisionJump(primaryAxis absoluteAxis, primarySpan, secondarySpan line[originZeroLine]) (originZeroLine, bool) {
	otherAxis := primaryAxis.otherAxis()
	trackLists := m.trackLists(otherAxis)
	secondaryCounts := m.trackCounts(otherAxis)
	secStart, secEnd := secondaryCounts.ozLineRangeToTrackRange(secondarySpan)

	if secStart < 0 {
		secStart = 0
	}
	if int(secEnd) > len(trackLists) {
		secEnd = int16(len(trackLists))
	}

	pStart, pEnd := int16(primarySpan.start), int16(primarySpan.end)
	var hasExtent bool
	var best int16
	for idx := secStart; idx < secEnd; idx++ {
		cell, ok := trackLists[idx].collisionExtent(pStart, pEnd)
		if !ok {
			continue
		}
		if !hasExtent || cell > best {
			best = cell
			hasExtent = true
		}
	}
	if !hasExtent {
		return 0, false
	}
	return originZeroLine(best + 1), true
}

func (m *cellOccupancyMatrix) occupiedTrackJump(axis absoluteAxis, span line[originZeroLine]) (originZeroLine, bool) {
	counts := m.trackCounts(axis)
	trackLists := m.trackLists(axis)
	start, end := counts.ozLineRangeToTrackRange(span)
	if start < 0 {
		start = 0
	}
	if int(end) > len(trackLists) {
		end = int16(len(trackLists))
	}
	for idx := int(end) - 1; idx >= int(start); idx-- {
		if !trackLists[idx].isEmpty() {
			return counts.trackToPrevOZLine(uint16(idx)) + 1, true
		}
	}
	return 0, false
}

func (m *cellOccupancyMatrix) rowIsOccupied(rowIndex int) bool {
	return rowIndex < len(m.rowIntervals) && !m.rowIntervals[rowIndex].isEmpty()
}

func (m *cellOccupancyMatrix) columnIsOccupied(colIndex int) bool {
	return colIndex < len(m.columnIntervals) && !m.columnIntervals[colIndex].isEmpty()
}

func (m *cellOccupancyMatrix) autoPlacementCursor(primaryAxis absoluteAxis, startAt originZeroLine) (originZeroLine, bool) {
	otherAxis := primaryAxis.otherAxis()
	counts := m.trackCounts(otherAxis)
	idx := counts.ozLineToNextTrack(startAt)
	lists := m.trackLists(otherAxis)
	if idx < 0 || int(idx) >= len(lists) {
		return 0, false
	}
	cur := lists[idx].autoPlacementCursor
	return cur.val, cur.ok
}

func (m *cellOccupancyMatrix) advanceAutoPlacementCursor(primaryAxis absoluteAxis, secondaryStart, primaryEnd originZeroLine) {
	trackIndex := int(m.trackCounts(primaryAxis.otherAxis()).ozLineToNextTrack(secondaryStart))
	var tracks []trackIntervals
	if primaryAxis == absoluteAxisHorizontal {
		tracks = m.rowIntervals
	} else {
		tracks = m.columnIntervals
	}
	cur := &tracks[trackIndex].autoPlacementCursor
	if !cur.ok || primaryEnd > cur.val {
		*cur = optOZLine{val: primaryEnd, ok: true}
	}
}
