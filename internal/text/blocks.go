package text

import (
	"iter"
	"math/bits"
	"unicode/utf8"

	"github.com/go-text/typesetting/bidi"
)

// Blocks is a multi-line text laid out one paragraph at a time
// (ADR-094 stage 1a). The text is split after every paragraph separator
// (Bidi_Class B: \n, \r, U+001C..U+001E, U+0085, U+2029; CR LF counts as
// one); \v, \f and U+2028 break lines within a paragraph. Each paragraph
// is shaped and broken into lines on its own, so an edit only lays out the
// paragraphs it touches, and a width change only breaks lines again.
//
// A paragraph owns its separator: the text of paragraph k is
// Text()[start:end] with the separator last. Text ending with a separator
// has no empty paragraph after it, as Layout has no line there: the caret
// at the end of such a text is on a virtual empty line (LineOf). The empty
// text has one empty paragraph.
//
// Lines are always wrapped (LayoutOptions.Wrap is taken as true) and never
// truncated (MaxLines and Ellipsis are ignored), as for multi-line fields.
//
// The Paragraph of each paragraph has offsets (Line.Start/End,
// Glyph.Cluster, the arguments of the Line caret methods) relative to the
// paragraph start and line boxes relative to the paragraph top; Glyph.Run
// indexes the runs passed to Blocks. Line tops and baselines from the text
// top come from Lines and Caret, which place them as Layout of the whole
// text does: adding the float32 top of a paragraph and the float32 top of
// one of its lines may round differently. Paragraphs and their lines are
// owned by the Blocks: they are read-only and valid until its next update.
// Blocks keeps the runs slice it is given, which must not be modified
// afterwards. A Blocks is not safe for concurrent use.
type Blocks struct {
	fs        *FontSystem
	s         string
	runs      []Run
	st        Style
	opt       LayoutOptions
	gen       uint64 // fs.gen of the fonts and web epochs the paragraphs were shaped with
	configGen uint64 // fs.configGen when the paragraphs were shaped
	paras     []block

	width  float32
	height float64
	lines  int
	// unshaped is set while some paragraph could not be shaped and has lines
	// without glyphs in place of its text (see keepLocked). The next update,
	// option or style change lays out everything again.
	unshaped bool

	// reshaped and rebroken count the paragraphs shaped and broken into
	// lines, for tests.
	reshaped, rebroken int
	remapped           int   // glyphs visited by run remapping, for tests
	runBuf             []Run // scratch: the runs of one paragraph
}

// block is one paragraph of a Blocks.
type block struct {
	start int     // byte offset of the paragraph in the text
	top   float64 // y of the paragraph top
	// height is the float64 sum of the line heights (p.Height is rounded),
	// so that paragraph tops plus Line.top give line tops as Layout does.
	// The sums are exact within the range given in layoutShaped (D3483).
	height float64
	// The paragraph's style runs are runs[run : run+nRuns], their End
	// clipped to the paragraph.
	run, nRuns int
	sh         *shaped
	p          *Paragraph
	sharedP    bool // p is shared via Blocks.Clone; copy before in-place remap
}

// NewBlocks lays out s with style runs (see LayoutRuns) paragraph by
// paragraph.
func (fs *FontSystem) NewBlocks(s string, runs []Run, st Style, opt LayoutOptions) *Blocks {
	b := &Blocks{fs: fs, st: st.normalize(), opt: blocksOptions(opt)}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	b.rebuildLocked(s, runs)
	return b
}

// blocksOptions normalizes opt for Blocks: never truncated, and forces Wrap
// true except when NoHangTrailingSpace is set with unbounded MaxWidth.
func blocksOptions(opt LayoutOptions) LayoutOptions {
	noHang := opt.NoHangTrailingSpace
	opt = opt.normalize()
	opt.Wrap = !(noHang && opt.MaxWidth <= 0)
	opt.MaxLines, opt.Ellipsis = 0, false
	return opt
}

// resetEmptyLocked leaves b in a valid empty state with one empty paragraph.
func (b *Blocks) resetEmptyLocked() {
	b.s, b.runs = "", nil
	clear(b.paras)
	b.paras = append(b.paras[:0], block{p: &Paragraph{Lines: []Line{{}}}})
	b.width, b.height, b.lines = 0, 0, 1
}

// rebuildLocked splits s into paragraphs and lays out all of them.
func (b *Blocks) rebuildLocked(s string, runs []Run) {
	b.rebuildWithRetryLocked(s, runs, 0)
}

func (b *Blocks) rebuildWithRetryLocked(s string, runs []Run, evictRetry int) {
	if b.fs.closed {
		b.resetEmptyLocked()
		return
	}
	b.s, b.runs = s, runs
	b.gen, b.configGen = b.fs.gen.Load(), b.fs.configGen.Load()
	b.unshaped = false
	// Old paragraphs left beyond the new ones would keep their texts alive.
	clear(b.paras)
	b.paras = b.paras[:0]
	ri := 0
	for start := 0; ; {
		end := paragraphEnd(s, start)
		blk := block{start: start}
		blk.run, blk.nRuns = clipRuns(runs, ri, start, end)
		ri = blk.run
		if !b.shapeOrKeepLocked(&blk, s[start:end]) {
			b.resetEmptyLocked()
			return
		}
		b.paras = append(b.paras, blk)
		if end == len(s) {
			break
		}
		start = end
	}
	b.aggregateWithRetry(0, evictRetry)
}

func alignRuneStart(s string, i int) int {
	i = min(max(i, 0), len(s))
	if i == 0 || i == len(s) || utf8.RuneStart(s[i]) {
		return i
	}
	// Walk back at most 3 bytes to locate a valid multi-byte rune containing i;
	// leave isolated continuation bytes in place so alignment never crosses an
	// ASCII byte or paragraph separator.
	for back := 1; back < utf8.UTFMax && i-back >= 0; back++ {
		j := i - back
		if utf8.RuneStart(s[j]) {
			if _, size := utf8.DecodeRuneInString(s[j:]); size > back {
				return j
			}
			break
		}
	}
	return i
}

// ParagraphAround returns the byte range of the paragraph at caret i,
// including its separator. A caret after a final separator selects nothing.
// Out-of-range offsets are clamped to [0, len(s)] and aligned to UTF-8 rune
// starts.
func ParagraphAround(s string, i int) (int, int) {
	i = alignRuneStart(s, i)
	if i > 0 && i < len(s) && s[i-1] == '\r' && s[i] == '\n' {
		i--
	}
	start := i
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:start])
		if paragraphSeparator(r) {
			break
		}
		start -= size
	}
	return start, paragraphEnd(s, i)
}

// paragraphEnd returns the end of the paragraph starting at byte offset i
// of s: just after its paragraph separator, or len(s).
func paragraphEnd(s string, i int) int {
	i = alignRuneStart(s, i)
	for ; i < len(s); i++ {
		switch s[i] {
		case '\n', 0x1C, 0x1D, 0x1E:
			return i + 1
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				return i + 2
			}
			return i + 1
		case 0xC2: // U+0085
			if i+1 < len(s) && s[i+1] == 0x85 {
				return i + 2
			}
		case 0xE2: // U+2029
			if i+2 < len(s) && s[i+1] == 0x80 && s[i+2] == 0xA9 {
				return i + 3
			}
		}
	}
	return len(s)
}

// clipRuns returns the runs that style bytes [start, end) of the text:
// runs[run : run+n]. shape gives a byte the first run whose End is beyond
// it, so these are the runs from the first that ends after start through
// the first that ends at or after end. from is a run index whose
// predecessors all end at or before start.
func clipRuns(runs []Run, from, start, end int) (run, n int) {
	run = from
	for run < len(runs) && runs[run].End <= start {
		run++
	}
	last := run
	for last < len(runs) && runs[last].End < end {
		last++
	}
	return run, min(last+1, len(runs)) - run
}

func hasNonLineBreak(s string) bool {
	for _, r := range s {
		if !IsLineBreak(r) {
			return true
		}
	}
	return false
}

// clipRunSlice adjusts a style Run from full-text byte coordinates to a
// clipped substring [start, end), keeping PadStart/PadEnd only when the run's
// first/last non-linebreak grapheme cluster lies inside [start, end).
func clipRunSlice(full string, r Run, prevEnd, start, end int) Run {
	origEnd := r.End
	if normPad(r.PadStart) > 0 && prevEnd < start {
		gStart := min(max(prevEnd, 0), len(full))
		if gStart > 0 {
			gStart = NextGrapheme(full, PrevGrapheme(full, gStart))
		}
		sEnd := min(max(start, 0), len(full))
		if gStart < sEnd && hasNonLineBreak(full[gStart:sEnd]) {
			r.PadStart = 0
		}
	}
	if normPad(r.PadEnd) > 0 && origEnd > end {
		eStart := min(max(end, 0), len(full))
		eEnd := min(max(origEnd, 0), len(full))
		if eStart < eEnd && hasNonLineBreak(full[eStart:eEnd]) {
			r.PadEnd = 0
		}
	}
	r.End = min(max(origEnd-start, 0), end-start)
	return r
}

// localRuns returns the runs of a paragraph [start, end) with End relative
// to start and clamped to the paragraph, in b.runBuf.
func (b *Blocks) localRuns(blk *block, end int) []Run {
	b.runBuf = b.runBuf[:0]
	for i, r := range b.runs[blk.run : blk.run+blk.nRuns] {
		prevEnd := 0
		if gi := blk.run + i; gi > 0 {
			prevEnd = b.runs[gi-1].End
		}
		b.runBuf = append(b.runBuf, clipRunSlice(b.s, r, prevEnd, blk.start, end))
	}
	return b.runBuf
}

// shapeLocked shapes and lays out paragraph blk, whose text is src.
func (b *Blocks) shapeLocked(blk *block, src string) bool {
	sh := b.fs.shape(src, b.localRuns(blk, blk.start+len(src)), b.st)
	if b.fs.closed || sh == nil {
		return false
	}
	blk.sh = sh
	b.reshaped++
	return b.breakLocked(blk)
}

// shapeOrKeepLocked is shapeLocked, except that a paragraph that cannot be
// shaped now keeps its text (see keepLocked). It returns false only when the
// font system is closed.
func (b *Blocks) shapeOrKeepLocked(blk *block, src string) bool {
	// Once a web glyph provider has changed the configuration generation, the
	// other paragraphs would be laid out for nothing, calling it again for each.
	stale := b.unshaped && b.configGen != b.fs.configGen.Load()
	if !stale && b.shapeLocked(blk, src) {
		return true
	}
	if b.fs.closed {
		return false
	}
	b.keepLocked(blk, src)
	return !b.fs.closed
}

// keepLocked gives blk, which cannot be shaped, the lines between the hard
// line breaks of its text src, without glyphs. They cover the bytes of src
// and have a height, so that Text, the offsets of carets and lines, and hit
// tests stay valid until it can be shaped. It never calls the web glyph
// provider, but may load a font, which can close the font system.
func (b *Blocks) keepLocked(blk *block, src string) {
	b.unshaped = true
	h, above := b.keptStrutLocked()
	emptyRTL := b.st.FallbackRightToLeft
	rtl := emptyRTL
	if src != "" {
		_, paras := b.fs.bidiLevels([]rune(src), bidi.Neutral, emptyRTL)
		rtl = len(paras) > 0 && paras[0].level&1 != 0
		if r, _ := utf8.DecodeLastRuneInString(src); IsLineBreak(r) && !paragraphSeparator(r) {
			emptyRTL = rtl
		}
	}
	p := &Paragraph{LineHeight: h, Baseline: above, EmptyRightToLeft: emptyRTL}
	y := 0.0
	for start := 0; len(p.Lines) == 0 || start < len(src); {
		end, next := hardLineEnd(src, start)
		p.Lines = append(p.Lines, Line{
			Start: start, End: end, src: src, RightToLeft: rtl,
			top: y, Height: h, Baseline: float32(y) + above, above: above,
		})
		y += float64(h)
		start = next
	}
	p.Height = float32(y)
	blk.sh, blk.p, blk.sharedP, blk.height = nil, p, false, y
}

// keptStrutLocked returns the height of the lines of a kept paragraph and
// their baseline below the line top: those of the base style when a font is
// registered, as the shaped lines will have, or else estimates. It only
// promises a positive height without calling the web glyph provider: runs of
// another size do not grow the lines as lineBox does once they are shaped.
func (b *Blocks) keptStrutLocked() (h, above float32) {
	fs, st := b.fs, b.st
	size := normSize(st.Size)
	if fs.sfntFaceCount > 0 {
		logical := float64(st.Size) / float64(st.Scale)
		ch := fs.chainForSize(effectiveWeight(st.Weight, st.BoldText), effectiveFamily(st), st.Italic, st.Lang, logical)
		if primary := fs.instance(ch.primary, logical); primary != nil {
			h, above = (&shaped{primary: primary, size: float64(size)}).strut(b.opt.LineHeight)
		}
	}
	if h > 0 {
		return h, above
	}
	h = b.opt.LineHeight
	if h <= 0 {
		h = max(size, 1)
	}
	return h, 0.8 * h
}

// hardLineEnd returns the end of the text before the first hard line break of
// s at or after start, and the end of that break (CR LF counts as one): both
// len(s) without one.
func hardLineEnd(s string, start int) (end, next int) {
	for i, r := range s[start:] {
		if !IsLineBreak(r) {
			continue
		}
		end = start + i
		next = end + utf8.RuneLen(r)
		if r == '\r' && next < len(s) && s[next] == '\n' {
			next++
		}
		return end, next
	}
	return len(s), len(s)
}

// breakLocked breaks the shaped paragraph blk into lines.
func (b *Blocks) breakLocked(blk *block) bool {
	if b.fs.closed || blk.sh == nil {
		return false
	}
	p := b.fs.layoutShaped(blk.sh, b.st, b.opt)
	if b.fs.closed || len(p.Lines) == 0 {
		return false
	}
	blk.p = p
	blk.sharedP = false
	b.rebroken++
	b.remapRuns(blk, 0, blk.nRuns)
	// The sum layoutShaped ended with: the last top plus its height.
	blk.height = 0
	if n := len(blk.p.Lines); n > 0 {
		last := &blk.p.Lines[n-1]
		blk.height = last.top + float64(last.Height)
	}
	return true
}

// needsRunRemap checks only the indexes actually used by this block.
// Shaped glyphs are in logical order, so explicit runs come first and
// any base-style glyphs come last, even for bidi text. Blocks never truncate.
func (sh *shaped) needsRunRemap(runsMoved, baseMoved bool) bool {
	if sh == nil {
		return false
	}
	gs := sh.glyphs
	return len(gs) > 0 && (runsMoved && gs[0].run != sh.base || baseMoved && gs[len(gs)-1].run == sh.base)
}

func (b *Blocks) remapRuns(blk *block, from, fromBase int) {
	if blk.sh.needsRunRemap(from != blk.run, fromBase != len(b.runs)) {
		if blk.sharedP {
			blk.p = cloneParagraph(blk.p, false, 0, 0, 0, 0)
			blk.sharedP = false
		}
		b.remapped += remapRuns(blk.p, from, fromBase, blk.run, len(b.runs))
	}
}

// remapRuns changes the Glyph.Run of p from indexes into one run list,
// where p's runs start at from and the base style is fromBase, to another,
// where they start at to and the base style is toBase. It returns the
// number of glyphs visited.
func remapRuns(p *Paragraph, from, fromBase, to, toBase int) (visited int) {
	for i := range p.Lines {
		visited += len(p.Lines[i].Glyphs)
		for j := range p.Lines[i].Glyphs {
			g := &p.Lines[i].Glyphs[j]
			if g.Run == fromBase {
				g.Run = toBase
			} else {
				g.Run += to - from
			}
		}
	}
	if p.truncHeadMask == 0 && p.truncMask == 0 && len(p.truncSlow) == 0 {
		return
	}
	oldHead, oldTail, oldSlow := p.truncHeadMask, p.truncMask, p.truncSlow
	p.truncHeadMask, p.truncMask, p.truncSlow = 0, 0, nil
	remap := func(r int, flags uint8) {
		if r == fromBase {
			r = toBase
		} else {
			r += to - from
		}
		if r >= 0 && flags != 0 {
			p.markRunTrunc(r, flags, toBase+1)
		}
	}
	for m := oldHead | oldTail; m != 0; m &= m - 1 {
		r := bits.TrailingZeros64(m)
		remap(r, uint8(oldTail>>uint(r)&1)|uint8((oldHead>>uint(r)&1)<<1))
	}
	for i, flags := range oldSlow {
		remap(64+i, flags)
	}
	return visited
}

// aggregate recomputes the paragraph tops from paragraph k on, and the
// width, height and line count. Tops are exact float64 sums of the line
// heights (D3483), so they do not depend on which paragraphs an update
// changed, and round to the tops Layout gives the whole text.
func (b *Blocks) aggregate(k int) {
	b.aggregateWithRetry(k, 0)
}

func (b *Blocks) aggregateWithRetry(k, evictRetry int) {
	if b.fs.closed {
		b.resetEmptyLocked()
		return
	}
	// A file callback may have registered fonts between paragraphs, or a web
	// glyph cold-epoch eviction may have bumped fs.gen. Do not start over when
	// a paragraph could not be shaped: a web glyph provider may change the
	// configuration on every call. Bound eviction retries to 1 so a document
	// exceeding the web archive quota cannot recurse indefinitely.
	if !b.unshaped {
		if b.configGen != b.fs.configGen.Load() {
			b.rebuildWithRetryLocked(b.s, b.runs, 0)
			return
		}
		if b.gen != b.fs.gen.Load() {
			if evictRetry < 1 {
				b.rebuildWithRetryLocked(b.s, b.runs, evictRetry+1)
				return
			}
			b.gen = b.fs.gen.Load()
		}
	}
	y := 0.0
	if k > 0 {
		prev := &b.paras[k-1]
		y = prev.top + prev.height
	}
	for i := k; i < len(b.paras); i++ {
		b.paras[i].top = y
		y += b.paras[i].height
	}
	b.height = y
	b.width, b.lines = 0, 0
	for i := range b.paras {
		b.width = max(b.width, b.paras[i].p.Width)
		b.lines += len(b.paras[i].p.Lines)
	}
}

// end returns the byte offset after paragraph k.
func (b *Blocks) end(k int) int {
	if k+1 < len(b.paras) {
		return b.paras[k+1].start
	}
	return len(b.s)
}

// Text returns the text.
func (b *Blocks) Text() string { return b.s }

// Paragraphs returns the number of paragraphs, at least 1.
func (b *Blocks) Paragraphs() int { return len(b.paras) }

// Paragraph returns the layout of paragraph k, its byte offset in the
// text and its top.
func (b *Blocks) Paragraph(k int) (p *Paragraph, start int, top float32) {
	blk := &b.paras[k]
	return blk.p, blk.start, float32(blk.top)
}

// emptyVirtualLine holds sentinel lines for Blocks.Caret on the virtual empty
// line after a trailing line break (0: LTR, 1: RTL). Callers' shift callbacks
// must treat the *Line argument as read-only (matching Blocks' line ownership
// contract) and must not rely on pointer identity across calls.
var emptyVirtualLine = [2]Line{
	{RightToLeft: false},
	{RightToLeft: true},
}

// ParagraphAt returns the paragraph holding byte offset i: the one whose
// bytes (separator included) contain i, the last one for the end of the
// text.
func (b *Blocks) ParagraphAt(i int) int {
	lo, hi := 0, len(b.paras)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if b.paras[m].start > i {
			hi = m
		} else {
			lo = m + 1
		}
	}
	return max(0, lo-1)
}

// ParagraphAtY returns the paragraph whose box contains y (from the top of
// the text): -1 above the first, Paragraphs() below the last.
func (b *Blocks) ParagraphAtY(y float32) int {
	if y < 0 {
		return -1
	}
	if y >= b.Height() {
		return len(b.paras)
	}
	lo, hi := 0, len(b.paras)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if float32(b.paras[m].top) > y {
			hi = m
		} else {
			lo = m + 1
		}
	}
	return max(0, lo-1)
}

// LineAtY returns the line whose box contains y (from the top of the
// text), as Paragraph.LineAt does for Layout of the whole text: line -1 of
// the first paragraph above the text, line len(Lines) of the last below
// it.
func (b *Blocks) LineAtY(y float32) (k, line int) {
	k = b.ParagraphAtY(y)
	if k < 0 {
		return 0, -1
	}
	if k == len(b.paras) {
		k--
		return k, len(b.paras[k].p.Lines)
	}
	blk := &b.paras[k]
	lines := blk.p.Lines
	// The first line whose rounded top is below y, as Paragraph.LineAt;
	// line 0 is at the paragraph top, at or above y. Tops rounded to the
	// same float32 give the last of them.
	lo, hi := 1, len(lines)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if blk.lineTop(m) > y {
			hi = m
		} else {
			lo = m + 1
		}
	}
	return k, lo - 1
}

// lineTop returns the top of line li of blk from the text top, as Layout
// of the whole text places it.
func (blk *block) lineTop(li int) float32 {
	return float32(blk.top + blk.p.Lines[li].top)
}

// lineOwnsSoftEnd reports whether byte offset lines[li].End with affinity a
// belongs to line li rather than falling through to li+1 at a soft wrap.
func lineOwnsSoftEnd(lines []Line, li int, a Affinity) bool {
	l := &lines[li]
	return li == len(lines)-1 || lines[li+1].Start > l.End || (a == AffinityBefore && l.CaretXAffinity(l.End, a) != l.CaretXAffinity(l.End, AffinityAfter))
}

// softWrapLineEnd returns the trailing-most caret position belonging to soft-
// wrapped line l (paragraph-relative), avoiding l.End which LineOf assigns to
// the following visual line.
func (b *Blocks) softWrapLineEnd(blk *block, l *Line) (int, Affinity) {
	if i, a, ok := l.MoveVisual(l.End, AffinityAfter, l.RightToLeft); ok && i != l.End {
		return i, a
	}
	return max(l.Start, PrevGrapheme(b.s, l.End+blk.start)-blk.start), AffinityStrong
}

// LineOf returns the line holding the caret at byte offset i with
// affinity a: line line of paragraph k. At a soft wrap the caret goes to
// the next line unless it is attached to the character before and drawn
// inside this line. virtual reports the empty line after a text ending
// with a line break, where line is len(Lines) of the last paragraph.
func (b *Blocks) LineOf(i int, a Affinity) (k, line int, virtual bool) {
	k = b.ParagraphAt(i)
	blk := &b.paras[k]
	lines := blk.p.Lines
	i -= blk.start
	if k == len(b.paras)-1 && i+blk.start == len(b.s) && lines[len(lines)-1].End < i {
		return k, len(lines), true
	}
	for li := range lines {
		l := &lines[li]
		if i < l.Start {
			return k, max(0, li-1), false
		}
		if i < l.End || (i == l.End && lineOwnsSoftEnd(lines, li, a)) {
			return k, li, false
		}
	}
	return k, len(lines) - 1, false
}

// Caret returns the position of the caret at byte offset i with affinity
// a, from the text origin: shift (nil: none) places each line, as for
// alignment; it gets the virtual empty line as a read-only sentinel Line with
// only RightToLeft set. Callers must not modify the *Line argument or rely on
// its pointer identity across calls.
func (b *Blocks) Caret(i int, a Affinity, shift func(*Line) float32) (x, y float32) {
	k, li, virtual := b.LineOf(i, a)
	if virtual {
		vl := &emptyVirtualLine[0]
		if b.EmptyRightToLeft() {
			vl = &emptyVirtualLine[1]
		}
		return shiftOf(shift, vl), b.Height()
	}
	blk := &b.paras[k]
	l := &blk.p.Lines[li]
	return shiftOf(shift, l) + l.CaretXAffinity(i-blk.start, a), blk.lineTop(li)
}

// CaretLine returns the vertical top and height of the line holding the caret
// at byte offset i with affinity a, from the text origin, without computing X.
func (b *Blocks) CaretLine(i int, a Affinity) (top, height float32) {
	k, li, virtual := b.LineOf(i, a)
	if virtual {
		return b.Height(), b.LineHeight()
	}
	blk := &b.paras[k]
	return blk.lineTop(li), blk.p.Lines[li].Height
}

func shiftOf(shift func(*Line) float32, l *Line) float32 {
	if shift == nil {
		return 0
	}
	return shift(l)
}

// IndexAt returns the byte offset and affinity of the caret closest to
// the point (x, y) from the text origin, the lines placed by shift: 0
// above the text, its end below it.
func (b *Blocks) IndexAt(x, y float32, shift func(*Line) float32) (int, Affinity) {
	k, li := b.LineAtY(y)
	switch {
	case li < 0:
		return 0, AffinityStrong
	case li >= len(b.paras[k].p.Lines):
		return len(b.s), AffinityStrong
	}
	blk := &b.paras[k]
	l := &blk.p.Lines[li]
	i, a := l.IndexAtX(x - shiftOf(shift, l))
	return i + blk.start, a
}

// Vertical moves the caret at byte offset i with affinity a one line up
// (dir -1) or down (dir 1), keeping its x: to the start of the text above
// the first line and to its end below the last.
func (b *Blocks) Vertical(i int, a Affinity, dir int, shift func(*Line) float32) (int, Affinity) {
	x, _ := b.Caret(i, a, shift)
	return b.VerticalAt(i, a, dir, x, shift)
}

// VerticalAt moves the caret at byte offset i with affinity a by dir lines
// toward the preserved horizontal target x (physical px): to the start of the
// text above the first line and to its end below the last.
func (b *Blocks) VerticalAt(i int, a Affinity, dir int, x float32, shift func(*Line) float32) (int, Affinity) {
	k, li, virtual := b.LineOf(i, a)
	if virtual {
		li = len(b.paras[k].p.Lines)
	}
	k, li = b.step(k, li, dir)
	switch {
	case k < 0:
		return 0, AffinityStrong
	case k >= len(b.paras):
		return len(b.s), AffinityStrong
	}
	blk := &b.paras[k]
	l := &blk.p.Lines[li]
	j, aff := l.IndexAtX(x - shiftOf(shift, l))
	if j == l.End && l.End > l.Start && !lineOwnsSoftEnd(blk.p.Lines, li, aff) {
		j, aff = b.softWrapLineEnd(blk, l)
	}
	return j + blk.start, aff
}

// step returns the line dir lines (-1 or 1) from line li of paragraph k
// (li may be len(Lines) of the last paragraph: after it), crossing
// paragraphs: k is -1 before the first line and Paragraphs() after the
// last.
func (b *Blocks) step(k, li, dir int) (int, int) {
	li += dir
	for li < 0 {
		k--
		if k < 0 {
			return k, 0
		}
		li += len(b.paras[k].p.Lines)
	}
	for li >= len(b.paras[k].p.Lines) {
		li -= len(b.paras[k].p.Lines)
		k++
		if k == len(b.paras) {
			return k, 0
		}
	}
	return k, li
}

// LineBounds returns the byte range of the line holding the caret at i
// with affinity a, without its line break: the end of the text on the
// virtual empty line after a final line break.
func (b *Blocks) LineBounds(i int, a Affinity) (start, end int) {
	k, li, virtual := b.LineOf(i, a)
	if virtual {
		return len(b.s), len(b.s)
	}
	blk := &b.paras[k]
	l := &blk.p.Lines[li]
	return l.Start + blk.start, l.End + blk.start
}

// CrossLine returns the caret past the edge of line line of paragraph k
// moving right or left: the start of the next line when that is the
// line's end edge, the end of the previous line otherwise. ok is false at
// the start or end of the text.
func (b *Blocks) CrossLine(k, line int, right bool) (int, Affinity, bool) {
	blk := &b.paras[k]
	l := &blk.p.Lines[line]
	if right != l.RightToLeft {
		if nk, nl := b.step(k, line, 1); nk < len(b.paras) {
			return b.paras[nk].p.Lines[nl].Start + b.paras[nk].start, AffinityStrong, true
		}
		if l.End+blk.start < len(b.s) {
			return len(b.s), AffinityStrong, true // the empty line after a final line break
		}
		return 0, 0, false
	}
	pk, pl := b.step(k, line, -1)
	if pk < 0 {
		return 0, 0, false
	}
	pb := &b.paras[pk]
	prev := &pb.p.Lines[pl]
	start := l.Start + blk.start
	if prev.End+pb.start < start {
		return prev.End + pb.start, AffinityAfter, true // before a hard break
	}
	// At a soft wrap the end of the previous line is the start of this
	// one, where the caret is drawn on this line: step back over the
	// grapheme at the previous line's end edge instead.
	i, a := b.softWrapLineEnd(pb, prev)
	return i + pb.start, a, true
}

// BlockLine is a line of a Blocks: line Index of paragraph Paragraph,
// whose byte offset is Start. Line offsets are relative to Start; Top and
// Baseline place the line from the text top, as Layout of the whole text
// does (Line.Top() and Line.Baseline are relative to the paragraph top).
type BlockLine struct {
	Line             *Line
	Paragraph, Index int
	Start            int
	Top, Baseline    float32
}

// Lines yields the lines from the one holding byte offset start through
// the one holding end (both with AffinityStrong, as LineOf), in order.
func (b *Blocks) Lines(start, end int) iter.Seq[BlockLine] {
	return func(yield func(BlockLine) bool) {
		k, li, _ := b.LineOf(start, AffinityStrong)
		ek, el, _ := b.LineOf(end, AffinityStrong)
		for ; k < ek || k == ek && li <= el; k, li = b.step(k, li, 1) {
			if k >= len(b.paras) {
				return
			}
			blk := &b.paras[k]
			if li >= len(blk.p.Lines) {
				return // the virtual empty line after a final line break
			}
			l := &blk.p.Lines[li]
			top := blk.lineTop(li)
			if !yield(BlockLine{l, k, li, blk.start, top, top + l.above}) {
				return
			}
		}
	}
}

// Width returns the largest paragraph Width.
func (b *Blocks) Width() float32 { return b.width }

// Height returns the total height of the paragraphs.
func (b *Blocks) Height() float32 { return float32(b.height) }

// LineCount returns the number of lines of all paragraphs.
func (b *Blocks) LineCount() int { return b.lines }

// LineHeight returns the base line height.
func (b *Blocks) LineHeight() float32 { return b.paras[0].p.LineHeight }

// Baseline returns the first line's baseline from the top.
func (b *Blocks) Baseline() float32 { return b.paras[0].p.Baseline }

// LinesFrom yields the lines from line line of paragraph k through the end
// of the text, in order. Negative indices clamp to the start of the line
// list or text.
func (b *Blocks) LinesFrom(k, line int) iter.Seq[BlockLine] {
	return func(yield func(BlockLine) bool) {
		pk, li := k, line
		if pk < 0 {
			pk, li = 0, 0
		} else if li < 0 {
			li = 0
		}
		for ; pk < len(b.paras); pk++ {
			blk := &b.paras[pk]
			lines := blk.p.Lines
			for ; li < len(lines); li++ {
				l := &lines[li]
				top := blk.lineTop(li)
				if !yield(BlockLine{l, pk, li, blk.start, top, top + l.above}) {
					return
				}
			}
			li = 0
		}
	}
}

// Counts returns the numbers of paragraphs shaped and broken into lines
// since b was created, for tests and benchmarks.
func (b *Blocks) Counts() (reshaped, rebroken int) { return b.reshaped, b.rebroken }

// EmptyRightToLeft returns the direction of the virtual empty line after a
// text ending with a line break (see Paragraph.EmptyRightToLeft).
func (b *Blocks) EmptyRightToLeft() bool { return b.paras[len(b.paras)-1].p.EmptyRightToLeft }
