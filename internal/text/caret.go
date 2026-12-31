package text

import (
	"cmp"
	"iter"
	"math"
	"slices"
)

const caretInlineCap = 128

func compareClusterByte(a, b cluster) int {
	return cmp.Compare(a.byte, b.byte)
}

func compareExtentLeft(a, b Extent) int {
	return cmp.Compare(a.Left, b.Left)
}

type visualSlot struct {
	seg grapheme
	idx int
}

func compareVisualSlot(a, b visualSlot) int {
	return compareVisual(a.seg, b.seg)
}

// cluster is the pen extent of a source cluster of a line.
type cluster struct {
	byte              int
	visualIndex       int // position before sorting by source byte
	left, right       float32
	rawLeft, rawRight float32
	rtl               bool
}

// rawAt interpolates the x of a fraction f of the cluster's glyph body
// (excluding outer inline padding), in reading order. The product is rounded
// before the sum so that no architecture fuses them (arm64 would): carets
// land on the same x everywhere.
func (c cluster) rawAt(f float32) float32 {
	d := float32((c.rawRight - c.rawLeft) * f)
	if c.rtl {
		return c.rawRight - d
	}
	return c.rawLeft + d
}

func (l *Line) contentEnd() int {
	if !l.hangingSpace {
		return l.End
	}
	e := l.End
	for e > l.Start && (l.src[e-1] == ' ' || l.src[e-1] == '\t') {
		e--
	}
	return e
}

func (l *Line) glyphExtent(i int, pen *float32) (left, right, rawLeft, rawRight float32) {
	if l.extra != nil && i < len(l.extra.glyphAdv) {
		e := l.extra.glyphAdv[i]
		*pen = e.right
		return e.left, e.right, e.rawLeft, e.rawRight
	}
	left = *pen
	*pen += l.Glyphs[i].Advance
	return left, *pen, left, *pen
}

// appendClusters appends the source clusters of the line in reading order
// (the ellipsis excluded) to dst and returns the pen extent they span together.
func (l *Line) appendClusters(dst []cluster) (cs []cluster, left, right float32) {
	cs = dst
	pen := l.startPen
	left, right = pen, pen
	sorted := true
	for i, g := range l.Glyphs {
		gLeft, gRight, gRawLeft, gRawRight := l.glyphExtent(i, &pen)
		if g.Cluster >= l.End { // ellipsis
			continue
		}
		if k := len(cs) - 1; k < 0 || cs[k].byte != g.Cluster {
			if k >= 0 && g.Cluster < cs[k].byte {
				sorted = false
			}
			if len(cs) == 0 {
				left = gLeft
			}
			cs = append(cs, cluster{
				byte:        g.Cluster,
				visualIndex: len(cs),
				left:        gLeft,
				rawLeft:     gRawLeft,
				rawRight:    gRawRight,
				rtl:         g.rtl,
			})
		}
		lastC := &cs[len(cs)-1]
		lastC.right = gRight
		lastC.rawRight = gRawRight
		right = gRight
	}
	if len(cs) == 0 && l.RightToLeft {
		left, right = pen, pen // after an ellipsis, which ends the paragraph on the left
	}
	if !sorted {
		slices.SortFunc(cs, compareClusterByte)
	}
	return cs, left, right
}

// clusterEnd returns the byte offset after cluster j of cs.
func (l *Line) clusterEnd(cs []cluster, j int) int {
	if j+1 < len(cs) {
		return cs[j+1].byte
	}
	return l.End
}

func isFinite32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

// monotonicLTRBounds reports whether l is strictly monotonic, contiguous, and
// LTR with finite extents, no negative advances, inverted padding, NaN extents,
// out-of-range clusters, or gaps from non-zero-width interior ellipses. When ok
// is true, content clusters sit in logical order with prevRight == nextLeft.
func (l *Line) monotonicLTRBounds() (left, right float32, ok bool) {
	if l.RightToLeft || !isFinite32(l.startPen) {
		return 0, 0, false
	}
	pen := l.startPen
	left, right = pen, pen
	hasContent := false
	prevCluster := l.Start
	prevRight := pen
	clusterRawLeft := pen
	for i, g := range l.Glyphs {
		gLeft, gRight, gRawLeft, gRawRight := l.glyphExtent(i, &pen)
		if g.Cluster >= l.End { // ellipsis
			continue
		}
		if g.rtl || g.Cluster < prevCluster {
			return 0, 0, false
		}
		if !(gLeft <= gRawLeft && gRawLeft <= gRawRight && gRawRight <= gRight) {
			return 0, 0, false
		}
		if !hasContent || g.Cluster != prevCluster {
			clusterRawLeft = gRawLeft
		}
		if !isFinite32(gLeft) || !isFinite32(gRight) || !isFinite32(gRawRight-clusterRawLeft) {
			return 0, 0, false
		}
		if hasContent && gLeft != prevRight {
			return 0, 0, false
		}
		if !hasContent {
			left = gLeft
			hasContent = true
		}
		right = gRight
		prevCluster = g.Cluster
		prevRight = gRight
	}
	return left, right, true
}

type clusterIter struct {
	l      *Line
	glyphI int
	pen    float32
	hasCur bool
	cur    cluster
}

func (it *clusterIter) readOne() (cluster, bool) {
	var c cluster
	found := false
	for it.glyphI < len(it.l.Glyphs) {
		g := it.l.Glyphs[it.glyphI]
		penBefore := it.pen
		gLeft, gRight, gRawLeft, gRawRight := it.l.glyphExtent(it.glyphI, &it.pen)
		if g.Cluster >= it.l.End {
			it.glyphI++
			continue
		}
		if !found {
			c = cluster{
				byte:     g.Cluster,
				left:     gLeft,
				right:    gRight,
				rawLeft:  gRawLeft,
				rawRight: gRawRight,
				rtl:      g.rtl,
			}
			found = true
			it.glyphI++
			continue
		}
		if g.Cluster != c.byte {
			it.pen = penBefore
			return c, true
		}
		c.right = gRight
		c.rawRight = gRawRight
		it.glyphI++
	}
	return c, found
}

func (it *clusterIter) next() (c cluster, end int, ok bool) {
	if !it.hasCur {
		var found bool
		it.cur, found = it.readOne()
		if !found {
			return cluster{}, 0, false
		}
		it.hasCur = true
	}
	c = it.cur
	nextC, hasNext := it.readOne()
	if hasNext {
		it.cur = nextC
		return c, nextC.byte, true
	}
	it.hasCur = false
	return c, it.l.End, true
}

// ltrGraphemeIter streams grapheme extents on a monotonic LTR line in O(1)
// stack space. All byte offsets live in absolute l.src coordinates [l.Start, l.End).
type ltrGraphemeIter struct {
	cIter    clusterIter
	gIter    graphemeIter
	lineLeft float32

	// Pending fallback grapheme whose end lies past the current cluster's end.
	hasCur bool
	cur    grapheme

	pendingCluster bool
	inCluster      bool
	clustersDone   bool
	curC           cluster
	curCEnd        int
	subIdx         int
	subCount       int
	curX           float32
}

func newLTRGraphemeIter(l *Line, lineLeft float32) ltrGraphemeIter {
	return ltrGraphemeIter{
		cIter:    clusterIter{l: l, pen: l.startPen},
		gIter:    graphemeIter{s: l.src, pos: l.Start, end: l.End},
		lineLeft: lineLeft,
	}
}

func (it *ltrGraphemeIter) beginCluster() {
	m := 0
	if it.hasCur {
		m = 1
	}
	probe := it.gIter
	for {
		a, _, ok := probe.next()
		if !ok || a >= it.curCEnd {
			break
		}
		m++
	}
	it.pendingCluster = false
	it.inCluster = true
	it.subIdx = 0
	it.subCount = m
	it.curX = it.curC.left
}

func (it *ltrGraphemeIter) stepCluster() (g grapheme, finalized bool) {
	nextX := it.curC.right
	if it.subIdx+1 < it.subCount {
		nextX = it.curC.rawAt(float32(it.subIdx+1) / float32(it.subCount))
	}
	if it.subIdx == 0 && it.hasCur {
		// Fallback mark extends the pending grapheme across cluster boundaries.
		it.hasCur = false
		g = grapheme{
			start: it.cur.start,
			end:   it.cur.end,
			left:  min(it.cur.left, it.curX),
			right: max(it.cur.right, nextX),
		}
	} else {
		a, b, _ := it.gIter.next()
		g = grapheme{start: a, end: b, left: it.curX, right: nextX}
	}
	it.curX = nextX
	it.subIdx++
	if it.subIdx == it.subCount {
		it.inCluster = false
	}
	if it.curCEnd < g.end {
		it.cur = g
		it.hasCur = true
		return grapheme{}, false
	}
	return g, true
}

func (it *ltrGraphemeIter) next() (grapheme, bool) {
	for {
		if it.inCluster {
			if g, ok := it.stepCluster(); ok {
				return g, true
			}
			continue
		}
		if it.pendingCluster {
			probe := it.gIter
			if _, b, ok := probe.next(); ok && b <= it.curC.byte {
				a, b, _ := it.gIter.next()
				return grapheme{start: a, end: b, left: it.lineLeft, right: it.lineLeft}, true
			}
			it.beginCluster()
			continue
		}
		if it.clustersDone {
			a, b, ok := it.gIter.next()
			if !ok {
				return grapheme{}, false
			}
			return grapheme{start: a, end: b, left: it.lineLeft, right: it.lineLeft}, true
		}
		c, cEnd, ok := it.cIter.next()
		if !ok {
			it.clustersDone = true
			continue
		}
		it.curC = c
		it.curCEnd = cEnd
		if it.hasCur {
			it.beginCluster()
		} else {
			it.pendingCluster = true
		}
	}
}

// Affinity picks one of the two places a caret can be drawn at a boundary
// between runs of different directions, where the text before the
// boundary and the text after it are not next to each other on screen.
type Affinity uint8

const (
	// AffinityStrong draws the caret where text in the paragraph's
	// direction would be inserted (the strong cursor of Pango and
	// CoreText).
	AffinityStrong Affinity = iota
	// AffinityBefore attaches the caret to the grapheme before it: it is
	// drawn at that grapheme's trailing edge, or at the line's start edge
	// when there is none.
	AffinityBefore
	// AffinityAfter attaches the caret to the grapheme after it: it is
	// drawn at that grapheme's leading edge, or at the line's end edge
	// when there is none.
	AffinityAfter
)

// grapheme is a grapheme of a line: its source bytes and the pen extent it
// covers.
type grapheme struct {
	start, end  int
	visualIndex int // visual index of the shaping cluster
	left, right float32
	rtl         bool
}

// leading and trailing return the edges of the grapheme at its start and end
// in reading order.
func (s grapheme) leading() float32 {
	if s.rtl {
		return s.right
	}
	return s.left
}

func (s grapheme) trailing() float32 {
	if s.rtl {
		return s.left
	}
	return s.right
}

// caretLine is a line prepared for caret queries: its graphemes in reading
// order and the pen extent of the line.
type caretLine struct {
	l           *Line
	segs        []grapheme
	left, right float32
}

// caretLine lists the graphemes of the line in reading order with the pen
// extents they cover. A grapheme inside a cluster of several (a ligature)
// gets an even share of the cluster's advance; one shaped as several
// clusters (a mark from a fallback font) covers all of them.
func (l *Line) caretLine() caretLine {
	return l.buildCaretLine(nil)
}

func (l *Line) buildCaretLine(segBuf []grapheme) caretLine {
	var clusterBuf [caretInlineCap]cluster
	cs, left, right := l.appendClusters(clusterBuf[:0])
	segs := segBuf[:0]
	it := graphemeIter{s: l.src, pos: l.Start, end: l.End}
	for {
		a, b, ok := it.next()
		if !ok {
			break
		}
		segs = append(segs, grapheme{start: a, end: b, left: left, right: left})
	}
	first := 0
	for j, c := range cs {
		ce := l.clusterEnd(cs, j)
		for first < len(segs) && segs[first].end <= c.byte {
			first++
		}
		last := first
		for last < len(segs) && segs[last].start < ce {
			last++
		}
		x, end := c.left, c.right
		if c.rtl {
			x, end = end, x
		}
		for k := first; k < last; k++ {
			next := end
			if k+1 < last {
				next = c.rawAt(float32(k+1-first) / float32(last-first))
			}
			s := &segs[k]
			lo, hi := min(x, next), max(x, next)
			if j > 0 && s.start < c.byte {
				// A fallback mark extends the preceding grapheme.
				s.left, s.right = min(s.left, lo), max(s.right, hi)
			} else {
				s.left, s.right, s.rtl = lo, hi, c.rtl
				s.visualIndex = c.visualIndex
			}
			x = next
		}
	}
	return caretLine{l, segs, left, right}
}

// edges returns the x of the line's start and end edges in reading order.
func (c *caretLine) edges() (start, end float32) {
	if c.l.RightToLeft {
		return c.right, c.left
	}
	return c.left, c.right
}

// boundary returns the index of the grapheme starting at byteIndex, clamped
// to the line and moved back to a grapheme boundary (len(segs) at the end
// of the line).
func (c *caretLine) boundary(byteIndex int) int {
	i := min(max(byteIndex, c.l.Start), c.l.End)
	lo, hi := 0, len(c.segs)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if c.segs[m].end > i {
			hi = m
		} else {
			lo = m + 1
		}
	}
	return lo
}

// index returns the byte offset of boundary k.
func (c *caretLine) index(k int) int {
	if k < len(c.segs) {
		return c.segs[k].start
	}
	return c.l.End
}

// resolve turns AffinityStrong at boundary k into the affinity that draws
// the strong caret: attached to the grapheme before when it runs in the
// paragraph's direction (or at the start of the line), to the one after
// otherwise.
func (c *caretLine) resolve(k int, a Affinity) Affinity {
	if a != AffinityStrong {
		return a
	}
	if k == 0 || c.segs[k-1].rtl == c.l.RightToLeft {
		return AffinityBefore
	}
	return AffinityAfter
}

// x returns the x of a caret at boundary k with affinity a.
func (c *caretLine) x(k int, a Affinity) float32 {
	start, end := c.edges()
	if c.resolve(k, a) == AffinityBefore {
		if k == 0 {
			return start
		}
		return c.segs[k-1].trailing()
	}
	if k == len(c.segs) {
		return end
	}
	return c.segs[k].leading()
}

// compareVisual preserves the shaped order of coincident clusters. Only
// graphemes sharing a cluster use its local reading direction to break ties.
func compareVisual(a, b grapheme) int {
	if r := cmp.Compare(a.left, b.left); r != 0 {
		return r
	}
	if r := cmp.Compare(a.right, b.right); r != 0 {
		return r
	}
	if r := cmp.Compare(a.visualIndex, b.visualIndex); r != 0 {
		return r
	}
	offset := func(g grapheme) int {
		if g.rtl {
			return -g.end
		}
		return g.start
	}
	return cmp.Compare(offset(a), offset(b))
}

// visual returns the grapheme indexes in visual order, left to right, and
// the inverse permutation.
func (c *caretLine) visual() (order, rank []int) {
	order = make([]int, len(c.segs))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int {
		return compareVisual(c.segs[i], c.segs[j])
	})
	rank = make([]int, len(order))
	for v, i := range order {
		rank[i] = v
	}
	return order, rank
}

func visualRankOf(slots []visualSlot, idx int) int {
	for v := range slots {
		if slots[v].idx == idx {
			return v
		}
	}
	return 0
}

// visualCaretSlot returns the visual position of a caret at boundary k with
// affinity a directly from the sorted slots without allocating an inverse rank slice.
func (c *caretLine) visualCaretSlot(slots []visualSlot, k int, a Affinity) int {
	n := len(c.segs)
	if c.resolve(k, a) == AffinityBefore {
		switch {
		case k == 0 && c.l.RightToLeft:
			return n
		case k == 0:
			return 0
		}
		r := visualRankOf(slots, k-1)
		if c.segs[k-1].rtl {
			return r // its trailing edge is its left one
		}
		return r + 1
	}
	switch {
	case k == n && c.l.RightToLeft:
		return 0
	case k == n:
		return n
	}
	r := visualRankOf(slots, k)
	if c.segs[k].rtl {
		return r + 1 // its leading edge is its right one
	}
	return r
}

// CaretX returns the x of the strong caret before byteIndex:
// CaretXAffinity(byteIndex, AffinityStrong).
func (l *Line) CaretX(byteIndex int) float32 {
	return l.CaretXAffinity(byteIndex, AffinityStrong)
}

// CaretXAffinity returns the x of a caret placed before byteIndex with
// affinity a. The index is clamped to the line and moved back to a
// grapheme boundary. In bidirectional text a boundary between runs of
// different directions has two candidate positions; a picks one.
func (l *Line) CaretXAffinity(byteIndex int, a Affinity) float32 {
	if lineLeft, lineRight, ok := l.monotonicLTRBounds(); ok {
		i := min(max(byteIndex, l.Start), l.End)
		if i == l.Start {
			return lineLeft
		}
		if i == l.End {
			return lineRight
		}
		it := newLTRGraphemeIter(l, lineLeft)
		for {
			g, ok := it.next()
			if !ok {
				return lineRight
			}
			if g.end > i {
				return g.left
			}
		}
	}
	var segBuf [caretInlineCap]grapheme
	c := l.buildCaretLine(segBuf[:0])
	return c.x(c.boundary(byteIndex), a)
}

// IndexAtX returns the caret nearest to x: a grapheme boundary byte index
// and the affinity that draws the caret there. Of the carets drawn at the
// same x it prefers a strong one, then one attached to text in the
// paragraph's direction or to an edge of the line, so that text typed in
// the paragraph's direction appears where the caret was placed.
func (l *Line) IndexAtX(x float32) (int, Affinity) {
	if lineLeft, _, ok := l.monotonicLTRBounds(); ok {
		bestIdx := l.Start
		bestD := lineLeft - x
		if bestD < 0 {
			bestD = -bestD
		}
		it := newLTRGraphemeIter(l, lineLeft)
		for {
			g, ok := it.next()
			if !ok {
				break
			}
			d := g.right - x
			if d < 0 {
				d = -d
			}
			if d < bestD {
				bestIdx, bestD = g.end, d
			}
			if g.right >= x {
				return bestIdx, AffinityStrong
			}
		}
		return bestIdx, AffinityStrong
	}
	var segBuf [caretInlineCap]grapheme
	c := l.buildCaretLine(segBuf[:0])
	bestK, bestA, bestD, bestRank := 0, AffinityStrong, float32(-1), 0
	for k := 0; k <= len(c.segs); k++ {
		strong := c.x(k, AffinityStrong)
		for _, a := range [...]Affinity{AffinityStrong, AffinityBefore, AffinityAfter} {
			cx, rank := strong, 0
			if a != AffinityStrong {
				if cx = c.x(k, a); cx == strong {
					continue
				}
				rank = 1
				if s := k - 1; a == AffinityAfter {
					s = k
					if s < len(c.segs) && c.segs[s].rtl != l.RightToLeft {
						rank = 2
					}
				} else if s >= 0 && c.segs[s].rtl != l.RightToLeft {
					rank = 2
				}
			}
			d := cx - x
			if d < 0 {
				d = -d
			}
			if bestD < 0 || d < bestD || d == bestD && rank < bestRank {
				bestK, bestA, bestD, bestRank = k, a, d, rank
			}
		}
	}
	return c.index(bestK), bestA
}

// MoveVisual moves a caret placed before byteIndex with affinity a over
// the next grapheme to its right (right true) or left on screen, and
// attaches it to that grapheme: the caret lands on the grapheme's far edge.
// Every grapheme takes one step, also across runs of different
// directions. ok is false when the caret is already at that edge of the
// line.
func (l *Line) MoveVisual(byteIndex int, a Affinity, right bool) (index int, affinity Affinity, ok bool) {
	if lineLeft, _, ok := l.monotonicLTRBounds(); ok {
		i := min(max(byteIndex, l.Start), l.End)
		it := newLTRGraphemeIter(l, lineLeft)
		hasPrev := false
		prevStart := 0
		for {
			g, ok := it.next()
			if !ok {
				break
			}
			if g.end > i {
				if right {
					return g.end, AffinityBefore, true
				}
				if hasPrev {
					return prevStart, AffinityAfter, true
				}
				return byteIndex, a, false
			}
			prevStart = g.start
			hasPrev = true
		}
		if !right && hasPrev {
			return prevStart, AffinityAfter, true
		}
		return byteIndex, a, false
	}
	var segBuf [caretInlineCap]grapheme
	c := l.buildCaretLine(segBuf[:0])
	var slotBuf [caretInlineCap]visualSlot
	slots := slotBuf[:0]
	if len(c.segs) > cap(slots) {
		slots = make([]visualSlot, 0, len(c.segs))
	}
	for i, s := range c.segs {
		slots = append(slots, visualSlot{seg: s, idx: i})
	}
	slices.SortFunc(slots, compareVisualSlot)
	v := c.visualCaretSlot(slots, c.boundary(byteIndex), a)
	if right {
		if v >= len(slots) {
			return byteIndex, a, false
		}
		s := slots[v].seg
		if s.rtl {
			return s.start, AffinityAfter, true
		}
		return s.end, AffinityBefore, true
	}
	if v <= 0 {
		return byteIndex, a, false
	}
	s := slots[v-1].seg
	if s.rtl {
		return s.end, AffinityBefore, true
	}
	return s.start, AffinityAfter, true
}

// Extent is a horizontal interval of a line, Left <= Right.
type Extent struct{ Left, Right float32 }

// AppendRangeExtents appends the visual horizontal intervals covered by source
// bytes [start, end) of l to dst, left to right, merging adjacent or overlapping
// intervals within the appended suffix only. Existing elements in dst[:len(dst)]
// are never modified or merged across. Both ends are clamped to [l.Start, l.End]
// and aligned back to grapheme boundaries. When the aligned range satisfies
// s0 >= s1 (including start >= end, reversed ranges, and ranges inside the
// same multi-byte grapheme), dst is returned unchanged.
//
// Allocation contract: on monotonic LTR lines at most one Extent is appended
// (0 allocs when cap(dst)-len(dst) >= 1); on BiDi or non-monotonic lines with
// <= 128 graphemes and <= 128 clusters, sorting and merging run in stack scratch
// buffers (0 allocs when dst has capacity for the merged suffix).
func (l *Line) AppendRangeExtents(dst []Extent, start, end int) []Extent {
	s := min(max(start, l.Start), l.End)
	e := min(max(end, l.Start), l.End)
	if s >= e {
		return dst
	}
	if lineLeft, lineRight, ok := l.monotonicLTRBounds(); ok {
		it := newLTRGraphemeIter(l, lineLeft)
		has0 := false
		s0, s1 := 0, l.End
		leftX, rightX := lineLeft, lineRight
		for {
			g, ok := it.next()
			if !ok {
				break
			}
			if !has0 && g.end > s {
				s0, leftX, has0 = g.start, g.left, true
			}
			if g.end > e {
				s1, rightX = g.start, g.left
				break
			}
		}
		if !has0 || s0 >= s1 {
			return dst
		}
		return append(dst, Extent{leftX, rightX})
	}
	var segBuf [caretInlineCap]grapheme
	c := l.buildCaretLine(segBuf[:0])
	k0, k1 := c.boundary(start), c.boundary(end)
	if k0 >= k1 {
		return dst
	}
	var extBuf [caretInlineCap]Extent
	exts := extBuf[:0]
	if n := k1 - k0; n > cap(exts) {
		exts = make([]Extent, 0, n)
	}
	for _, seg := range c.segs[k0:k1] {
		exts = append(exts, Extent{seg.left, seg.right})
	}
	slices.SortFunc(exts, compareExtentLeft)
	merged := exts[:0]
	for _, ex := range exts {
		if k := len(merged) - 1; k >= 0 && ex.Left <= merged[k].Right {
			merged[k].Right = max(merged[k].Right, ex.Right)
			continue
		}
		merged = append(merged, ex)
	}
	return append(dst, merged...)
}

// RangeExtents returns the visual intervals covered by the source bytes
// [start, end) of the line, left to right; both ends are clamped to the
// line and moved back to grapheme boundaries. Left-to-right text gives at
// most one interval, from CaretX(start) to CaretX(end); a range across
// runs of different directions can give several.
func (l *Line) RangeExtents(start, end int) []Extent {
	return l.AppendRangeExtents(nil, start, end)
}

// FirstVisualSpan returns the physical x interval [x0, x1] and covered source
// byte range [first, last) of the longest visually contiguous prefix of [start,
// end) on l. Both ends are clamped to [l.Start, l.End] and aligned back to
// grapheme boundaries; ok is false when the aligned range is empty.
//
// Allocation contract: monotonic LTR lines allocate 0 times regardless of line
// length; BiDi or non-monotonic lines allocate 0 times for <= 128 graphemes and
// <= 128 clusters, falling back to heap scratch buffers beyond that threshold.
func (l *Line) FirstVisualSpan(start, end int) (x0, x1 float32, first, last int, ok bool) {
	s := min(max(start, l.Start), l.End)
	e := min(max(end, l.Start), l.End)
	if s >= e {
		return 0, 0, 0, 0, false
	}
	if lineLeft, lineRight, mono := l.monotonicLTRBounds(); mono {
		return l.firstVisualSpanLTR(s, e, lineLeft, lineRight)
	}
	var segBuf [caretInlineCap]grapheme
	c := l.buildCaretLine(segBuf[:0])
	k0, k1 := c.boundary(s), c.boundary(e)
	if k0 >= k1 {
		return 0, 0, 0, 0, false
	}
	var slotBuf [caretInlineCap]visualSlot
	var rankBuf [caretInlineCap]int
	slots := slotBuf[:0]
	var ranks []int
	if len(c.segs) > caretInlineCap {
		slots = make([]visualSlot, 0, len(c.segs))
		ranks = make([]int, len(c.segs))
	} else {
		ranks = rankBuf[:len(c.segs)]
	}
	for i, seg := range c.segs {
		slots = append(slots, visualSlot{seg: seg, idx: i})
	}
	slices.SortFunc(slots, compareVisualSlot)
	// Ranks skip one value at every physical gap, such as an interior ellipsis.
	gaps, reach := 0, slots[0].seg.right
	for v := range slots {
		if slots[v].seg.left > reach {
			gaps++
		}
		reach = max(reach, slots[v].seg.right)
		ranks[slots[v].idx] = v + gaps
	}
	minR, maxR := ranks[k0], ranks[k0]
	curX0, curX1 := c.segs[k0].left, c.segs[k0].right
	bestX0, bestX1, bestKLast := curX0, curX1, k0
	for k := k0 + 1; k < k1; k++ {
		r := ranks[k]
		if r < minR {
			minR = r
		}
		if r > maxR {
			maxR = r
		}
		curX0 = min(curX0, c.segs[k].left)
		curX1 = max(curX1, c.segs[k].right)
		// Since ranks are distinct and skip a value at every gap, prefix [k0, k]
		// is visually contiguous without holes iff maxR - minR == k - k0.
		if maxR-minR == k-k0 {
			bestX0, bestX1, bestKLast = curX0, curX1, k
		}
	}
	return bestX0, bestX1, c.segs[k0].start, c.segs[bestKLast].end, true
}

func (l *Line) firstVisualSpanLTR(s, e int, lineLeft, lineRight float32) (x0, x1 float32, first, last int, ok bool) {
	it := newLTRGraphemeIter(l, lineLeft)
	has0 := false
	first, last = 0, l.End
	x0, x1 = lineLeft, lineRight
	for {
		g, more := it.next()
		if !more {
			break
		}
		if !has0 && g.end > s {
			first, x0, has0 = g.start, g.left, true
		}
		if g.end > e {
			last, x1 = g.start, g.left
			break
		}
	}
	if !has0 || first >= last {
		return 0, 0, 0, 0, false
	}
	return x0, x1, first, last, true
}

// RangeBoxes yields the horizontal bounding box of each successive range
// from offsets in text order. Empty ranges and ranges outside the line
// yield a zero-width box at the corresponding caret. The same caret
// geometry serves all ranges in the query.
//
// Zero-allocation usage requires an inlined `for box := range l.RangeBoxes(offsets)`
// loop so the iterator closure and its stack scratch buffer do not escape.
func (l *Line) RangeBoxes(offsets []int) iter.Seq[Extent] {
	return func(yield func(Extent) bool) {
		var segBuf [caretInlineCap]grapheme
		c := l.buildCaretLine(segBuf[:0])
		for i := 1; i < len(offsets); i++ {
			start, end := c.boundary(offsets[i-1]), c.boundary(offsets[i])
			x := c.x(start, AffinityBefore)
			box := Extent{x, x}
			if start < end {
				g := c.segs[start]
				box = Extent{g.left, g.right}
				for _, g := range c.segs[start+1 : end] {
					box.Left, box.Right = min(box.Left, g.left), max(box.Right, g.right)
				}
			}
			if !yield(box) {
				return
			}
		}
	}
}

// RunSegment is one visually contiguous fragment of glyphs for a single style
// Run on a laid out Line (excluding any truncation ellipsis; AppendRunSegments
// excludes hanging trailing spaces for decoration boxes, whereas
// AppendLineRunSegments(..., true) includes them for link hit rects). Left <=
// Right match the same advance intervals used by caret positioning and selection extents.
type RunSegment struct {
	Run                    int
	Left, Right            float32
	MinCluster, MaxCluster int
	OpenLeft, OpenRight    bool
}

type segRunMeta struct {
	run, minC, maxC  int
	startRTL, endRTL bool
}

// AppendLineRunSegments appends line run segments without open/close flags,
// excluding any truncation ellipsis; link hit rects pass includeHanging=true
// to include hanging trailing spaces while decoration boxes pass false.
func (p *Paragraph) AppendLineRunSegments(dst []RunSegment, lineIdx int, includeHanging bool) []RunSegment {
	if p == nil || lineIdx < 0 || lineIdx >= len(p.Lines) {
		return dst
	}
	l := &p.Lines[lineIdx]
	ce := l.contentEnd()
	if includeHanging {
		ce = l.End
	}
	base := len(dst)
	pen := l.startPen
	lastIdx := -1
	for i, g := range l.Glyphs {
		gLeft, gRight, _, _ := l.glyphExtent(i, &pen)
		if g.Cluster >= ce {
			continue
		}
		if k := len(dst) - 1; k >= base && lastIdx == i-1 && dst[k].Run == g.Run {
			dst[k].Right = gRight
			dst[k].MinCluster = min(dst[k].MinCluster, g.Cluster)
			dst[k].MaxCluster = max(dst[k].MaxCluster, g.Cluster)
		} else {
			dst = append(dst, RunSegment{
				Run:        g.Run,
				Left:       gLeft,
				Right:      gRight,
				MinCluster: g.Cluster,
				MaxCluster: g.Cluster,
			})
		}
		lastIdx = i
	}
	return dst
}

// AppendRunSegments appends visual decoration-box segments (excluding hanging
// trailing spaces and truncation ellipsis) for lineIdx of p to dst. Adjacent
// same-Run content glyphs on lineIdx are merged into one segment, with OpenLeft
// and OpenRight reflecting slice box-decoration-break semantics across line
// wraps, Bidi splits, and truncation.
func (p *Paragraph) AppendRunSegments(dst []RunSegment, lineIdx int) []RunSegment {
	base := len(dst)
	dst = p.AppendLineRunSegments(dst, lineIdx, false)
	if len(dst) == base {
		return dst
	}
	l := &p.Lines[lineIdx]

	const inlineMetaCap = 16
	var metaBuf [inlineMetaCap]segRunMeta
	meta := metaBuf[:0]
	var metaMap map[int]int
	minRun, maxRun := dst[base].Run, dst[base].Run
	lookupMeta := func(r int) int {
		if metaMap != nil {
			if idx, ok := metaMap[r]; ok {
				return idx
			}
			return -1
		}
		for i := range meta {
			if meta[i].run == r {
				return i
			}
		}
		return -1
	}
	for k := base; k < len(dst); k++ {
		r := dst[k].Run
		if lookupMeta(r) >= 0 {
			continue
		}
		idx := len(meta)
		if idx == inlineMetaCap && metaMap == nil {
			metaMap = make(map[int]int, inlineMetaCap*2)
			for i := range meta {
				metaMap[meta[i].run] = i
			}
		}
		if metaMap != nil {
			metaMap[r] = idx
		}
		meta = append(meta, segRunMeta{run: r, minC: 1<<31 - 1, maxC: -1})
		minRun, maxRun = min(minRun, r), max(maxRun, r)
	}

	updateGlyph := func(g Glyph) {
		idx := lookupMeta(g.Run)
		if idx < 0 {
			return
		}
		m := &meta[idx]
		if g.Cluster < m.minC {
			m.minC = g.Cluster
			m.startRTL = g.rtl
		}
		if g.Cluster > m.maxC {
			m.maxC = g.Cluster
			m.endRTL = g.rtl
		}
	}
	for _, g := range l.Glyphs {
		if g.Cluster < l.End {
			updateGlyph(g)
		}
	}
	for li := lineIdx - 1; li >= 0; li-- {
		ol := &p.Lines[li]
		lineMaxRun := -1
		for _, g := range ol.Glyphs {
			if g.Cluster >= ol.End {
				continue
			}
			lineMaxRun = max(lineMaxRun, g.Run)
			if g.Run >= minRun && g.Run <= maxRun {
				updateGlyph(g)
			}
		}
		if lineMaxRun >= 0 {
			break
		}
	}
	for li := lineIdx + 1; li < len(p.Lines); li++ {
		ol := &p.Lines[li]
		lineMinRun := -1
		for _, g := range ol.Glyphs {
			if g.Cluster >= ol.End {
				continue
			}
			if lineMinRun < 0 || g.Run < lineMinRun {
				lineMinRun = g.Run
			}
			if g.Run >= minRun && g.Run <= maxRun {
				updateGlyph(g)
			}
		}
		if lineMinRun >= 0 {
			break
		}
	}

	for k := base; k < len(dst); k++ {
		s := &dst[k]
		m := &meta[lookupMeta(s.Run)]
		hasStart := s.MinCluster == m.minC && !p.isRunHeadTruncated(s.Run)
		hasEnd := s.MaxCluster == m.maxC && !p.isRunTruncated(s.Run)
		switch {
		case hasStart && hasEnd:
			s.OpenLeft, s.OpenRight = false, false
		case hasStart:
			s.OpenLeft, s.OpenRight = m.startRTL, !m.startRTL
		case hasEnd:
			s.OpenLeft, s.OpenRight = !m.endRTL, m.endRTL
		default:
			s.OpenLeft, s.OpenRight = true, true
		}
	}
	return dst
}
