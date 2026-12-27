package text

import (
	"cmp"
	"iter"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/go-text/typesetting/segmenter"
)

// GraphemeBoundaries returns the byte offsets of all UAX#29 grapheme cluster
// boundaries of s, including 0 and len(s).
func GraphemeBoundaries(s string) []int {
	if s == "" {
		return []int{0}
	}
	runes := make([]rune, 0, len(s))
	offs := make([]int, 0, len(s))
	for i, r := range s {
		runes = append(runes, r)
		offs = append(offs, i)
	}
	var seg segmenter.Segmenter
	seg.Init(runes)
	out := make([]int, 0, len(runes)+1)
	for it := seg.GraphemeIterator(); it.Next(); {
		out = append(out, offs[it.Grapheme().Offset])
	}
	return append(out, len(s))
}

// ForEachGrapheme invokes fn with byte bounds [start, end) for each UAX #29
// grapheme cluster in s in linear time, stopping early when fn returns false.
func ForEachGrapheme(s string, fn func(start, end int) bool) {
	if s == "" {
		return
	}
	ascii := true
	for i := range len(s) {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		for i := 0; i < len(s); {
			next := i + 1
			if s[i] == '\r' && next < len(s) && s[next] == '\n' {
				next++
			}
			if !fn(i, next) {
				return
			}
			i = next
		}
		return
	}
	runes := make([]rune, 0, len(s))
	offs := make([]int, 0, len(s))
	for i, r := range s {
		runes = append(runes, r)
		offs = append(offs, i)
	}
	var seg segmenter.Segmenter
	seg.Init(runes)
	start := 0
	for it := seg.GraphemeIterator(); it.Next(); {
		off := offs[it.Grapheme().Offset]
		if off > start {
			if !fn(start, off) {
				return
			}
			start = off
		}
	}
	if start < len(s) {
		fn(start, len(s))
	}
}

const (
	graphemeInlineCap    = 128 // stack buffer rune capacity before heap fallback
	graphemeParaMaxBytes = 512 // paragraphs within this limit skip cut-point search
	graphemeWindowRadius = 128 // bytes kept on each side of i when cutting long lines
)

// isGraphemeSafeIsolator reports whether a rune is outside every stateful
// UAX #29 rule (not Control/CR/LF, Prepend, Extend, ZWJ, SpacingMark, RI,
// Hangul, Extended_Pictographic, or Indic consonant/linker), so two adjacent
// isolators always have a cluster boundary between them and reset parser state.
func isGraphemeSafeIsolator(r rune) bool {
	return (r >= 0x20 && r <= 0x7E) || (r >= 0x4E00 && r <= 0x9FFF)
}

// graphemeWindow returns byte bounds [start:end] around byte offset i that
// lie on true global UAX #29 grapheme boundaries and isolate local context.
func graphemeWindow(s string, i int, prev bool) (int, int) {
	base := min(i, len(s))
	leftEnd := base
	if prev && leftEnd > 0 && s[leftEnd-1] == '\n' {
		leftEnd--
	}
	paraStart := 0
	if nl := strings.LastIndexByte(s[:leftEnd], '\n'); nl >= 0 {
		paraStart = nl + 1
	}
	paraEnd := len(s)
	if nl := strings.IndexByte(s[base:], '\n'); nl >= 0 {
		paraEnd = base + nl + 1
	}
	if paraEnd-paraStart <= graphemeParaMaxBytes {
		return paraStart, paraEnd
	}
	winStart := paraStart
	if pos := base - graphemeWindowRadius; pos > paraStart {
		for pos > paraStart && !utf8.RuneStart(s[pos]) {
			pos--
		}
		if pos > paraStart {
			rRight, _ := utf8.DecodeRuneInString(s[pos:paraEnd])
			for pos > paraStart {
				rLeft, sz := utf8.DecodeLastRuneInString(s[paraStart:pos])
				if isGraphemeSafeIsolator(rLeft) && isGraphemeSafeIsolator(rRight) {
					winStart = pos
					break
				}
				pos -= sz
				rRight = rLeft
			}
		}
	}
	winEnd := paraEnd
	if pos := base + graphemeWindowRadius; pos < paraEnd {
		for pos < paraEnd && !utf8.RuneStart(s[pos]) {
			pos++
		}
		if pos < paraEnd && pos > winStart {
			rLeft, _ := utf8.DecodeLastRuneInString(s[winStart:pos])
			for pos < paraEnd {
				rRight, sz := utf8.DecodeRuneInString(s[pos:paraEnd])
				if isGraphemeSafeIsolator(rLeft) && isGraphemeSafeIsolator(rRight) {
					winEnd = pos
					break
				}
				pos += sz
				rLeft = rRight
			}
		}
	}
	return winStart, winEnd
}

func iterWindowGrapheme(s string, start, end, target int, prev bool) int {
	win := s[start:end]
	if win == "" {
		return start
	}
	var runeStack [graphemeInlineCap]rune
	var offStack [graphemeInlineCap]int
	var runes []rune
	var offs []int
	n := len(win)
	if n > graphemeInlineCap {
		n = utf8.RuneCountInString(win)
	}
	if n <= graphemeInlineCap {
		runes = runeStack[:0]
		offs = offStack[:0]
	} else {
		runes = make([]rune, 0, n)
		offs = make([]int, 0, n)
	}
	for off, r := range win {
		runes = append(runes, r)
		offs = append(offs, off)
	}
	var seg segmenter.Segmenter
	seg.Init(runes)
	if !prev {
		for it := seg.GraphemeIterator(); it.Next(); {
			b := start + offs[it.Grapheme().Offset]
			if b > target {
				return b
			}
		}
		return end
	}
	last := start
	for it := seg.GraphemeIterator(); it.Next(); {
		b := start + offs[it.Grapheme().Offset]
		if b >= target {
			return last
		}
		last = b
	}
	return last
}

// NextGrapheme returns the first grapheme boundary after byte index i, or
// len(s) when there is none.
func NextGrapheme(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	if i < 0 {
		return 0
	}
	if s[i] < 0x80 {
		if s[i] < 0x20 || s[i] == 0x7F {
			if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				return i + 2
			}
			return i + 1
		}
		if i+1 == len(s) || s[i+1] < 0x80 {
			return i + 1
		}
	}
	start, end := graphemeWindow(s, i, false)
	return iterWindowGrapheme(s, start, end, i, false)
}

// PrevGrapheme returns the last grapheme boundary before byte index i, or 0
// when there is none.
func PrevGrapheme(s string, i int) int {
	if i <= 0 {
		return 0
	}
	if i > len(s) {
		return len(s)
	}
	if s[i-1] < 0x80 {
		if s[i-1] == '\n' && i >= 2 && s[i-2] == '\r' {
			return i - 2
		}
		if i == 1 || s[i-2] < 0x80 || s[i-1] < 0x20 || s[i-1] == 0x7F {
			return i - 1
		}
	}
	start, end := graphemeWindow(s, i, true)
	return iterWindowGrapheme(s, start, end, i, true)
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

// clusters lists the source clusters of the line in reading order (the
// ellipsis excluded) and the pen extent they span together.
func (l *Line) clusters() (cs []cluster, left, right float32) {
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
		slices.SortFunc(cs, func(a, b cluster) int { return a.byte - b.byte })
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

// stops returns the grapheme boundaries of the line as byte offsets.
func (l *Line) stops() []int {
	b := GraphemeBoundaries(l.src[l.Start:l.End])
	for i := range b {
		b[i] += l.Start
	}
	return b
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
	cs, left, right := l.clusters()
	st := l.stops()
	segs := make([]grapheme, len(st)-1)
	for k := range segs {
		segs[k] = grapheme{start: st[k], end: st[k+1], left: left, right: left}
	}
	first := 0
	for j, c := range cs {
		ce := l.clusterEnd(cs, j)
		for first < len(segs) && st[first+1] <= c.byte {
			first++
		}
		last := first
		for last < len(segs) && st[last] < ce {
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
	return sort.Search(len(c.segs), func(k int) bool { return c.segs[k].end > i })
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

// slot returns the visual position of a caret at boundary k with affinity
// a: 0 on the left of the leftmost grapheme, len(segs) on the right of the
// rightmost.
func (c *caretLine) slot(rank []int, k int, a Affinity) int {
	n := len(c.segs)
	if c.resolve(k, a) == AffinityBefore {
		switch {
		case k == 0 && c.l.RightToLeft:
			return n
		case k == 0:
			return 0
		case c.segs[k-1].rtl:
			return rank[k-1] // its trailing edge is its left one
		}
		return rank[k-1] + 1
	}
	switch {
	case k == n && c.l.RightToLeft:
		return 0
	case k == n:
		return n
	case c.segs[k].rtl:
		return rank[k] + 1 // its leading edge is its right one
	}
	return rank[k]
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
	c := l.caretLine()
	return c.x(c.boundary(byteIndex), a)
}

// IndexAtX returns the caret nearest to x: a grapheme boundary byte index
// and the affinity that draws the caret there. Of the carets drawn at the
// same x it prefers a strong one, then one attached to text in the
// paragraph's direction or to an edge of the line, so that text typed in
// the paragraph's direction appears where the caret was placed.
func (l *Line) IndexAtX(x float32) (int, Affinity) {
	c := l.caretLine()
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
	c := l.caretLine()
	order, rank := c.visual()
	v := c.slot(rank, c.boundary(byteIndex), a)
	if right {
		if v >= len(order) {
			return byteIndex, a, false
		}
		s := c.segs[order[v]]
		if s.rtl {
			return s.start, AffinityAfter, true
		}
		return s.end, AffinityBefore, true
	}
	if v <= 0 {
		return byteIndex, a, false
	}
	s := c.segs[order[v-1]]
	if s.rtl {
		return s.end, AffinityBefore, true
	}
	return s.start, AffinityAfter, true
}

// Extent is a horizontal interval of a line, Left <= Right.
type Extent struct{ Left, Right float32 }

// RangeExtents returns the visual intervals covered by the source bytes
// [start, end) of the line, left to right; both ends are clamped to the
// line and moved back to grapheme boundaries. Left-to-right text gives at
// most one interval, from CaretX(start) to CaretX(end); a range across
// runs of different directions can give several.
func (l *Line) RangeExtents(start, end int) []Extent {
	c := l.caretLine()
	k0, k1 := c.boundary(start), c.boundary(end)
	if k0 >= k1 {
		return nil
	}
	out := make([]Extent, 0, k1-k0)
	for _, s := range c.segs[k0:k1] {
		out = append(out, Extent{s.left, s.right})
	}
	slices.SortFunc(out, func(a, b Extent) int { return cmp.Compare(a.Left, b.Left) })
	merged := out[:0]
	for _, e := range out {
		if k := len(merged) - 1; k >= 0 && e.Left <= merged[k].Right {
			merged[k].Right = max(merged[k].Right, e.Right)
			continue
		}
		merged = append(merged, e)
	}
	return merged
}

// RangeBoxes yields the horizontal bounding box of each successive range
// from offsets in text order. Empty ranges and ranges outside the line
// yield a zero-width box at the corresponding caret. The same caret
// geometry serves all ranges in the query.
func (l *Line) RangeBoxes(offsets []int) iter.Seq[Extent] {
	return func(yield func(Extent) bool) {
		c := l.caretLine()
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
