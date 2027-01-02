package text

import (
	"slices"
	"strings"
)

// Update replaces the text with s and the runs with runs after an edit
// that replaced bytes [start, oldEnd) of the old text with bytes
// [start, newEnd) of s, the rest of the text unchanged (as changedRange
// reports; start == oldEnd == newEnd when only the runs change). Only the
// paragraphs whose text the edit changed are laid out again, and those
// whose runs changed; later paragraphs move. A range inconsistent with
// the texts, or one splitting a paragraph separator, lays out everything
// again.
func (b *Blocks) Update(s string, runs []Run, start, oldEnd, newEnd int) {
	b.fs.mu.Lock()
	defer b.fs.mu.Unlock()
	if b.fs.closed {
		return
	}
	old := b.s
	if b.unshaped || b.gen != b.fs.gen.Load() || start < 0 || start > oldEnd || oldEnd > len(old) || start > newEnd || newEnd > len(s) ||
		len(old)-oldEnd != len(s)-newEnd || old == "" || s == "" {
		b.rebuildLocked(s, runs)
		return
	}
	delta := newEnd - oldEnd

	// Old paragraphs [i0, i1) hold the edit; they become new ones laid
	// out from rs to re in s.
	i0, i1, rs, re := 0, 0, 0, 0
	if start != oldEnd || start != newEnd {
		i0, i1, rs, re = b.editParagraphRange(start, oldEnd, start < len(s) && s[start] == '\n')
		re += delta
	}
	oldRuns := b.runs
	b.s, b.runs = s, runs
	var added []block
	p := rs
	for p < re {
		added = append(added, block{start: p})
		p = paragraphEnd(s, p)
	}
	// The last new paragraph ends where the old ones after the region
	// start, unless the range splits a separator.
	if p != re || len(added) == 0 && i1-i0 == len(b.paras) {
		b.rebuildLocked(s, runs)
		return
	}
	// The last old paragraph of the region is kept when it starts after
	// the edit at its new start: the paragraph after a separator replaced
	// by another or a LF joining the CR before, or after paragraphs
	// inserted or deleted whole.
	for len(added) > 0 && i1 > i0 {
		last := added[len(added)-1].start
		if last < newEnd || b.paras[i1-1].start+delta != last {
			break
		}
		added = added[:len(added)-1]
		i1--
	}
	b.paras = slices.Replace(b.paras, i0, i1, added...)
	for i := i0 + len(added); i < len(b.paras); i++ {
		b.paras[i].start += delta
	}

	// Clip the new runs to every paragraph. Lay out the new paragraphs
	// and those whose clipped runs changed; renumber the runs of the
	// others. Run ends are text offsets: even the same runs can style a
	// moved paragraph differently.
	first := len(b.paras)
	if len(added) > 0 || i1 > i0 {
		first = i0
	}
	plain := len(oldRuns) == 0 && len(runs) == 0
	ri := 0
	for i := range b.paras {
		blk := &b.paras[i]
		if i >= i0 && i < i0+len(added) {
			end := b.end(i)
			blk.run, blk.nRuns = clipRuns(runs, ri, blk.start, end)
			ri = blk.run
			if !b.reshapeLocked(blk, end) {
				b.resetEmptyLocked()
				return
			}
			continue
		}
		if plain {
			continue
		}
		end := b.end(i)
		oldRun, oldN := blk.run, blk.nRuns
		blk.run, blk.nRuns = clipRuns(runs, ri, blk.start, end)
		ri = blk.run
		from := blk.start
		if i >= i0+len(added) {
			from -= delta
		}
		if !sameClippedRuns(old, oldRuns, oldRun, oldN, from, s, runs, blk.run, blk.nRuns, blk.start, end-blk.start) {
			if !b.reshapeLocked(blk, end) {
				b.resetEmptyLocked()
				return
			}
			first = min(first, i)
		} else {
			b.remapRuns(blk, oldRun, len(oldRuns))
		}
	}
	b.aggregate(first)
}

// reshapeLocked shapes and lays out paragraph blk of an update, which
// ends at end, from a copy of its text. Lines refer to the text they were
// shaped from: as substrings of each new text, the paragraphs an update
// keeps would keep every edited text alive; as copies, only the text of
// the last full build stays alive with them.
func (b *Blocks) reshapeLocked(blk *block, end int) bool {
	return b.shapeOrKeepLocked(blk, strings.Clone(b.s[blk.start:end]))
}

// endsWithSeparator reports whether s ends with a paragraph separator.
func endsWithSeparator(s string) bool {
	n := len(s)
	switch {
	case n == 0:
		return false
	case s[n-1] == '\n' || s[n-1] == '\r' || s[n-1] >= 0x1C && s[n-1] <= 0x1E:
		return true
	case n >= 2 && s[n-2:] == "\u0085":
		return true
	}
	return n >= 3 && s[n-3:] == "\u2029"
}

// sameClippedRuns reports whether the runs a[ai:ai+an] of a paragraph at
// aStart in oldText and b[bi:bi+bn] of one at bStart in newText style a
// paragraph of length n alike after per-paragraph slice clipping.
func sameClippedRuns(oldText string, a []Run, ai, an, aStart int, newText string, b []Run, bi, bn, bStart, n int) bool {
	if an != bn {
		return false
	}
	for k := range an {
		xPrev, yPrev := 0, 0
		if ai+k > 0 {
			xPrev = a[ai+k-1].End
		}
		if bi+k > 0 {
			yPrev = b[bi+k-1].End
		}
		x := clipRunSlice(oldText, a[ai+k], xPrev, aStart, aStart+n)
		y := clipRunSlice(newText, b[bi+k], yPrev, bStart, bStart+n)
		if x != y {
			return false
		}
	}
	return true
}

// SetOptions changes the line breaking options. Width, line height and
// word breaking changes break lines again without shaping.
func (b *Blocks) SetOptions(opt LayoutOptions) {
	opt = blocksOptions(opt)
	b.fs.mu.Lock()
	defer b.fs.mu.Unlock()
	if b.fs.closed {
		return
	}
	if b.unshaped || b.gen != b.fs.gen.Load() {
		b.opt = opt
		b.rebuildLocked(b.s, b.runs)
		return
	}
	if opt == b.opt {
		return
	}
	b.opt = opt
	for i := range b.paras {
		if !b.breakLocked(&b.paras[i]) {
			b.resetEmptyLocked()
			return
		}
	}
	b.aggregate(0)
}

// SetStyle changes the paragraph style, shaping every paragraph again
// when it differs.
func (b *Blocks) SetStyle(st Style) {
	st = st.normalize()
	b.fs.mu.Lock()
	defer b.fs.mu.Unlock()
	if b.fs.closed {
		return
	}
	if st == b.st && !b.unshaped && b.gen == b.fs.gen.Load() {
		return
	}
	b.st = st
	b.rebuildLocked(b.s, b.runs)
}

// Reset replaces the text, runs, style and options in place, laying out every
// paragraph again while reusing b's slice backing where possible.
func (b *Blocks) Reset(s string, runs []Run, st Style, opt LayoutOptions) {
	st = st.normalize()
	opt = blocksOptions(opt)
	b.fs.mu.Lock()
	defer b.fs.mu.Unlock()
	if b.fs.closed {
		return
	}
	b.st = st
	b.opt = opt
	b.rebuildLocked(s, runs)
}

// editParagraphRange returns the paragraph range [i0, i1) and byte range
// [rs, re) in b covered by editing bytes [start, oldEnd). When joinPrevCR is
// true, a region starting right after a trailing '\r' pulls the preceding
// paragraph into the range so later insertions of '\n' cannot alter the
// prefix paragraph boundary.
func (b *Blocks) editParagraphRange(start, oldEnd int, joinPrevCR bool) (i0, i1, rs, re int) {
	// The region starts at the paragraph holding start, or at the end
	// of a text ending with a separator, where the edit appends
	// paragraphs. A LF inserted or brought after a CR at the region
	// start joins the paragraph before. The region ends after the
	// paragraph holding oldEnd, whose separator stays a boundary.
	i0 = b.ParagraphAt(start)
	rs = b.paras[i0].start
	if start == len(b.s) && endsWithSeparator(b.s) {
		i0, rs = len(b.paras), len(b.s)
	}
	if rs == start && i0 > 0 && b.s[rs-1] == '\r' && joinPrevCR {
		i0--
		rs = b.paras[i0].start
	}
	i1, re = len(b.paras), len(b.s)
	if oldEnd < len(b.s) {
		i1 = b.ParagraphAt(oldEnd) + 1
		re = b.end(i1 - 1)
	}
	return i0, i1, rs, re
}

// Clone returns an independent shallow copy of b that shares existing shaped
// and broken paragraphs without shaping or breaking lines again. Both b and
// the clone mark shared paragraphs copy-on-write so subsequent Update calls on
// either side cannot mutate the other's Paragraphs or slice backing.
func (b *Blocks) Clone() *Blocks {
	if b == nil {
		return nil
	}
	b.fs.mu.Lock()
	defer b.fs.mu.Unlock()
	for i := range b.paras {
		b.paras[i].sharedP = true
	}
	return &Blocks{
		fs:        b.fs,
		s:         b.s,
		runs:      slices.Clone(b.runs),
		st:        b.st,
		opt:       b.opt,
		gen:       b.gen,
		configGen: b.configGen,
		paras:     slices.Clone(b.paras),
		width:     b.width,
		height:    b.height,
		lines:     b.lines,

		unshaped: b.unshaped,
	}
}

// ExtractEditSpan extracts a standalone layout holding the paragraphs of b
// overlapping [start, oldEnd), plus the counts of untouched prefix and suffix
// paragraphs around them. It reuses b's shaped paragraphs without calling the
// shaper. When an insertion sits after a trailing separator other than '\r',
// there are no overlapping old paragraphs and span is nil.
func (b *Blocks) ExtractEditSpan(start, oldEnd int) (span *Blocks, headParas, tailParas int, ok bool) {
	b.fs.mu.Lock()
	defer b.fs.mu.Unlock()
	if b.fs.closed || b.gen != b.fs.gen.Load() || start < 0 || start > oldEnd || oldEnd > len(b.s) {
		return nil, 0, 0, false
	}
	if b.s == "" {
		return b.sliceSpanLocked(0, len(b.paras), 0, 0), 0, 0, true
	}
	i0, i1, rs, re := b.editParagraphRange(start, oldEnd, true)
	tailParas = len(b.paras) - i1
	if i0 == i1 {
		return nil, i0, tailParas, true
	}
	return b.sliceSpanLocked(i0, i1, rs, re), i0, tailParas, true
}

func (b *Blocks) sliceSpanLocked(i0, i1, rs, re int) *Blocks {
	spanText := strings.Clone(b.s[rs:re])
	r0 := b.paras[i0].run
	r1 := r0
	for i := i0; i < i1; i++ {
		r1 = max(r1, b.paras[i].run+b.paras[i].nRuns)
	}
	var spanRuns []Run
	if len(b.runs) > 0 && r0 < r1 {
		spanRuns = slices.Clone(b.runs[r0:r1])
		for k := range spanRuns {
			prevEnd := 0
			if gi := r0 + k; gi > 0 {
				prevEnd = b.runs[gi-1].End
			}
			spanRuns[k] = clipRunSlice(b.s, spanRuns[k], prevEnd, rs, re)
		}
	}
	paras := make([]block, i1-i0)
	unshaped := false
	for k := range paras {
		src := b.paras[i0+k]
		unshaped = unshaped || src.sh == nil
		remap := src.sh.needsRunRemap(r0 != 0, len(spanRuns) != len(b.runs))
		p := cloneParagraph(src.p, remap, r0, len(b.runs), 0, len(spanRuns))
		paras[k] = block{
			start:  src.start - rs,
			height: src.height,
			run:    src.run - r0,
			nRuns:  src.nRuns,
			sh:     src.sh,
			p:      p,
		}
	}
	span := &Blocks{
		fs:        b.fs,
		s:         spanText,
		runs:      spanRuns,
		st:        b.st,
		opt:       b.opt,
		gen:       b.gen,
		configGen: b.configGen,
		paras:     paras,

		unshaped: unshaped,
	}
	span.aggregate(0)
	return span
}

func cloneParagraph(p *Paragraph, remap bool, from, fromBase, to, toBase int) *Paragraph {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Lines = slices.Clone(p.Lines)
	cp.truncSlow = slices.Clone(p.truncSlow)
	for i := range cp.Lines {
		cp.Lines[i].Glyphs = slices.Clone(cp.Lines[i].Glyphs)
	}
	if remap {
		remapRuns(&cp, from, fromBase, to, toBase)
	}
	return &cp
}
