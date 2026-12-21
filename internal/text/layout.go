package text

import "math"

const ellipsisText = "\u2026"

// span is a line before glyph conversion: content runes [a, b), advance
// measured up to rune w (w < b when trailing spaces hang).
type span struct{ a, b, w int }

// layoutShaped breaks sh into lines and applies MaxLines/ellipsis.
func (fs *FontSystem) layoutShaped(sh *shaped, st Style, opt LayoutOptions) *Paragraph {
	if fs.closed || sh == nil || sh.primary == nil {
		return &Paragraph{}
	}
	spans, more := sh.breakLines(opt.MaxWidth, opt.Wrap, opt.BreakWords, opt.MaxLines)
	p := &Paragraph{Lines: make([]Line, 0, len(spans)), Truncated: more, EmptyRightToLeft: st.FallbackRightToLeft}
	var ell *shaped
	for i, sp := range spans {
		cut := false
		if opt.Ellipsis {
			last := more && i == len(spans)-1
			overflow := false
			if !opt.Wrap && opt.MaxWidth > 0 {
				over := int64(noInk)
				if sh.reorders(sp.a) {
					over = sh.overhang(sp.a, sp.b)
				}
				overflow = !sh.fits(sp.a, sp.w, sh.inkMax(sp.a, sp.b), over, opt.MaxWidth)
			}
			cut = last || overflow
		}
		var l Line
		if cut {
			if ell == nil {
				ell = fs.shapeCached(ellipsisText, st)
				if fs.closed || ell == nil {
					return &Paragraph{}
				}
			}
			if q, ok := sh.ellipsisCut(sp.a, sp.b, ell, opt.MaxWidth); ok {
				l = sh.line(sp.a, q, q, ell)
			} else {
				// Not even "…" fits: an empty line is the only line that Fits.
				l = sh.line(sp.a, sp.a, sp.a, nil)
			}
			p.Truncated = true
		} else {
			l = sh.line(sp.a, sp.b, sp.w, nil)
		}
		if len(sh.runes) == 0 {
			l.RightToLeft = p.EmptyRightToLeft
		}
		p.Lines = append(p.Lines, l)
		p.Width = max(p.Width, l.Width, l.InkRight)
	}
	if end := len(sh.runes); end != 0 && !paragraphSeparator(sh.runes[end-1]) && IsLineBreak(sh.runes[end-1]) {
		p.EmptyRightToLeft = p.Lines[len(p.Lines)-1].RightToLeft
	}
	var strut float32
	p.LineHeight, strut = sh.strut(opt.LineHeight)
	p.Baseline = strut
	// Line boxes. A line's top is the float64 sum of the heights above it,
	// rounded once in Top, so that tops do not depend on where the sum
	// starts: Blocks adds the same in-paragraph sums to paragraph tops
	// (D3483). The sums are exact, and Blocks matches Layout bit for bit,
	// while every line is at least 1 px tall and the text at most 2^30 px:
	// beyond that they may differ in the last bit. Uniform lines get
	// i*LineHeight.
	var y float64
	for i := range p.Lines {
		l := &p.Lines[i]
		above, h := sh.lineBox(l, strut, p.LineHeight, opt.LineHeight)
		top := float32(y)
		l.top, l.Height, l.Baseline, l.above = y, h, top+above, above
		y += float64(h)
	}
	p.Height = float32(y)
	if len(p.Lines) > 0 {
		p.Baseline = p.Lines[0].Baseline
	}
	if p.Truncated && len(sh.styles) > 0 {
		p.markTruncatedRuns(sh)
	}
	return p
}

const truncBitTail, truncBitHead uint8 = 1, 2

// markTruncatedRuns records runs whose logical first or last glyph in sh was
// omitted from p.Lines, keeping boundary closure accurate across partial cuts.
func (p *Paragraph) markTruncatedRuns(sh *shaped) {
	nRuns := len(sh.styles)
	li := 0
	for k, g := range sh.glyphs {
		if k > 0 && sh.glyphs[k-1].run == g.run || int(g.run) >= nRuns {
			continue
		}
		b := sh.byteOff[g.cluster]
		for li < len(p.Lines) && p.Lines[li].End <= b {
			li++
		}
		if li >= len(p.Lines) || b < p.Lines[li].Start {
			p.markRunTrunc(int(g.run), truncBitHead, nRuns)
		}
	}
	li = len(p.Lines) - 1
	for k := len(sh.glyphs) - 1; k >= 0; k-- {
		g := sh.glyphs[k]
		if k < len(sh.glyphs)-1 && sh.glyphs[k+1].run == g.run || int(g.run) >= nRuns {
			continue
		}
		b := sh.byteOff[g.cluster]
		for li >= 0 && p.Lines[li].Start > b {
			li--
		}
		if li < 0 || b >= p.Lines[li].End {
			p.markRunTrunc(int(g.run), truncBitTail, nRuns)
		}
	}
}

func (p *Paragraph) markRunTrunc(r int, bit uint8, nRuns int) {
	if r < 64 {
		p.truncHeadMask |= uint64((bit>>1)&1) << uint(r)
		p.truncMask |= uint64(bit&1) << uint(r)
		return
	}
	if idx := r - 64; idx >= len(p.truncSlow) {
		grown := make([]uint8, max(nRuns-64, idx+1))
		copy(grown, p.truncSlow)
		p.truncSlow = grown
	}
	p.truncSlow[r-64] |= bit
}

func (p *Paragraph) isRunTruncFlag(r int, mask uint64, bit uint8) bool {
	if r < 0 {
		return false
	}
	if r < 64 {
		return mask&(1<<uint(r)) != 0
	}
	idx := r - 64
	return idx < len(p.truncSlow) && p.truncSlow[idx]&bit != 0
}

func (p *Paragraph) isRunHeadTruncated(r int) bool {
	return p.isRunTruncFlag(r, p.truncHeadMask, truncBitHead)
}
func (p *Paragraph) isRunTruncated(r int) bool { return p.isRunTruncFlag(r, p.truncMask, truncBitTail) }

// strut returns the base style's line height (lh, or the primary font's
// when lh is 0) and its baseline below the line top: CSS half-leading,
// extra line height is split above and below.
func (sh *shaped) strut(lh float32) (lineHeight, above float32) {
	m := sh.primary.metrics(sh.size)
	lineHeight = lh
	if lineHeight <= 0 {
		lineHeight = m.LineHeight
	}
	return lineHeight, (lineHeight-(m.Ascent+m.Descent))/2 + m.Ascent
}

// lineBox returns the line's height and its baseline below the line top.
// The base style is the strut (base ascent and line height); runs of
// another size add their own half-leading box (line height lh scaled by
// size, or their font's line height when lh is 0), aligned on the baseline.
func (sh *shaped) lineBox(l *Line, baseAbove, baseH, lh float32) (above, h float32) {
	above, below, h := baseAbove, baseH-baseAbove, baseH
	grown := false
	last := -1
	for _, g := range l.Glyphs {
		if g.Run == last {
			continue
		}
		last = g.Run
		if g.Run < 0 || g.Run >= len(sh.styles) {
			continue
		}
		st := sh.styles[g.Run]
		if st.size == sh.size || st.primary == nil {
			continue // same size: covered by the strut
		}
		m := st.primary.metrics(st.size)
		rl := m.LineHeight
		if lh > 0 && sh.size > 0 {
			rl = lh * float32(st.size/sh.size)
		}
		a := (rl-(m.Ascent+m.Descent))/2 + m.Ascent
		if a > above {
			above, grown = a, true
		}
		if d := rl - a; d > below {
			below, grown = d, true
		}
	}
	if grown {
		h = above + below
	}
	return above, h
}

// breakLines greedily fills lines. It stops after limit lines (0: no limit)
// and then reports whether source text remains.
func (sh *shaped) breakLines(maxW float32, wrap, breakWords bool, limit int) (spans []span, more bool) {
	return sh.scanLines(maxW, wrap, breakWords, limit, nil)
}

// scanLines optionally counts the runes in the ranges measured for tests.
func (sh *shaped) scanLines(maxW float32, wrap, breakWords bool, limit int, visits *int) (spans []span, more bool) {
	if len(sh.segs) == 0 {
		return []span{{0, 0, 0}}, false
	}
	bounded := wrap && maxW > 0
	start, from, w := 0, 0, 0 // [start, from) accepted, measured up to w
	ink, over := int64(noInk), int64(noInk)
	emit := func(next int) bool {
		spans = append(spans, span{start, from, w})
		start, from, w = next, next, next
		ink, over = noInk, noInk
		return limit > 0 && len(spans) == limit
	}
	for si, sg := range sh.segs {
		end := int(sg.contentEnd)
		// Try a whole segment after earlier words. Only the first word
		// on a line may be split: measure it incrementally, so each
		// overflowing cluster is retried at most once on the next line.
		split := bounded && breakWords && start == from
		reorder := bounded && sh.reorders(start)
		for from < end {
			p := end
			if split {
				p = from + 1
				for !sh.bound[p] {
					p++
				}
			}
			if visits != nil {
				*visits += p - from
			}
			widthEnd := p
			if wrap {
				widthEnd = sh.trimmedEnd(w, from, p)
			}
			if bounded {
				// The prefix positions can reject even a long next word
				// without visiting any of its glyphs.
				if from == start || px(sh.pos[widthEnd]-sh.pos[start]) <= maxW {
					ink = max(ink, sh.inkMax(from, p))
					if reorder {
						over = max(over, sh.overhang(from, p))
					}
				}
				// Always keep at least one cluster (or one whole word
				// without BreakWords), even when it alone overflows.
				if from > start && !sh.fits(start, widthEnd, ink, over, maxW) {
					if emit(from) {
						return spans, true
					}
					split = breakWords
					continue
				}
			}
			from, w = p, widthEnd
		}
		if sg.hard || si == len(sh.segs)-1 {
			if emit(int(sg.end)) {
				return spans, int(sg.end) < len(sh.runes)
			}
		}
	}
	return spans, false
}

// ellipsisCut returns the largest q such that runes [a, q) followed by the
// ellipsis fit maxW (<= 0: unbounded). q is a grapheme/cluster boundary in
// [a, b] with trailing spaces removed. ok is false if not even the bare
// ellipsis fits. The ellipsis follows rune q in reading order, which puts
// it on the left of a right-to-left line: for lines that may be reordered
// the ink is also bounded by the advance plus the overhang (see fits).
func (sh *shaped) ellipsisCut(a, b int, ell *shaped, maxW float32) (q int, ok bool) {
	en := len(ell.runes)
	ellAdv, ellInk := ell.pos[en], ell.inkMax(0, en)
	reorder := sh.reorders(a)
	ellOver := int64(noInk)
	if reorder {
		ellOver = ell.overhang(0, en)
	}
	best := -1
	ink, over := int64(noInk), int64(noInk)
	prev, c := a, a
	for p := a; p <= b; p++ {
		if p > a {
			if !sh.bound[p] {
				continue
			}
			ink = max(ink, sh.inkMax(prev, p))
			if reorder {
				over = max(over, sh.overhang(prev, p))
			}
			c = sh.trimmedEnd(c, prev, p)
			prev = p
		}
		w := sh.pos[c] - sh.pos[a]
		if maxW <= 0 {
			best = c
			continue
		}
		if px(w) > maxW {
			break
		}
		lineInk := int64(noInk)
		if ink != noInk {
			lineInk = ink - sh.pos[a]
		}
		if ellInk != noInk {
			lineInk = max(lineInk, w+ellInk)
		}
		if o := max(over, ellOver); o != noInk {
			lineInk = max(lineInk, w+ellAdv+o)
		}
		if px(w+ellAdv) <= maxW && (lineInk == noInk || px(lineInk) <= maxW) {
			best = c
		}
	}
	return best, best >= 0
}

// line converts glyphs of runes [a, b) into a Line whose advance is
// measured up to rune w; ell, if set, follows rune b in reading order.
// Glyphs come out in visual order: a line of bidirectional text is split
// into level runs (lineItem) that are reordered by rule L2, and within a
// right-to-left run the glyph clusters are placed from right to left.
func (sh *shaped) line(a, b, w int, ell *shaped) Line {
	g0, g1 := sh.gstart[a], sh.gstart[b]
	count := int(g1 - g0)
	if ell != nil {
		count += len(ell.glyphs)
	}
	l := Line{
		Glyphs: make([]Glyph, 0, count),
		Start:  sh.byteOff[a],
		End:    sh.byteOff[b],
		src:    sh.src,
	}
	var para bidiPara
	var levels []int8
	if sh.levels != nil {
		para = sh.para(a)
		levels = sh.lineLevels(a, b, para.level)
	}
	l.RightToLeft = para.level&1 != 0
	m := sh.primary.metrics(sh.size)
	l.Ascent, l.Descent = m.Ascent, m.Descent
	if len(sh.runPads) > 0 {
		sh.layoutPaddedLine(a, b, w, ell, &l, levels, para)
		return l
	}
	l.hangingSpace = w < b
	inkL, inkR := int64(math.MaxInt64), int64(noInk)
	gl, gr := int64(math.MaxInt64), int64(math.MinInt64)
	var last *faceRec
	lastRun := uint32(math.MaxUint32)
	add := func(g sglyph, origin int64, cluster int, rtl bool) {
		size := sh.size
		if int(g.run) < len(sh.styles) {
			size = sh.styles[g.run].size
		}
		x := g.pen + int64(g.xoff) - origin
		gl, gr = min(gl, x), max(gr, x, x+int64(g.adv))
		l.Glyphs = append(l.Glyphs, Glyph{
			Face: g.face.id, ID: g.id,
			X: px(x), Y: -px(int64(g.yoff)),
			Advance: px(int64(g.adv)), rtl: rtl, Cluster: cluster, Run: int(g.run), Size: float32(size),
		})
		if g.inkR != noInk {
			inkL, inkR = min(inkL, g.inkL-origin), max(inkR, g.inkR-origin)
		}
		if g.face != last || g.run != lastRun {
			last, lastRun = g.face, g.run
			fm := g.face.metrics(size)
			l.Ascent, l.Descent = max(l.Ascent, fm.Ascent), max(l.Descent, fm.Descent)
		}
	}
	addEllipsis := func(origin int64) {
		for _, g := range ell.glyphs {
			g.run = sh.base // the paragraph's style, not the first run's
			add(g, origin, l.End, l.RightToLeft)
		}
		l.ellipsis = uint16(min(len(ell.glyphs), math.MaxUint16))
	}
	origin := sh.pos[a]
	width := sh.pos[w] - origin
	if levels == nil {
		for _, g := range sh.glyphs[g0:g1] {
			add(g, origin, sh.byteOff[g.cluster], false)
		}
		if ell != nil {
			// Ellipsis glyphs are positioned after rune b, in the same 26.6
			// arithmetic as ellipsisCut.
			off := sh.pos[b] - origin
			addEllipsis(-off)
			width = off + ell.pos[len(ell.runes)]
		}
	} else {
		items := sh.lineItems(a, b, levels)
		// The ellipsis is one more item at the paragraph level.
		itemLevels := make([]int8, len(items), len(items)+1)
		for i, it := range items {
			itemLevels[i] = it.level
		}
		if ell != nil {
			itemLevels = append(itemLevels, para.level)
		}
		// Trailing spaces, which do not count in the width, hang at the end
		// edge of the paragraph: on the left of a right-to-left one.
		var pen int64
		if l.RightToLeft {
			pen = -(sh.pos[b] - sh.pos[w])
		}
		l.startPen = px(pen)
		for _, i := range visualOrder(itemLevels) {
			if i == len(items) {
				addEllipsis(-pen)
				pen += ell.pos[len(ell.runes)]
				continue
			}
			it := items[i]
			if it.level&1 == 0 {
				for _, g := range sh.glyphs[it.g0:it.g1] {
					add(g, sh.pos[it.s]-pen, sh.byteOff[g.cluster], false)
				}
			} else {
				// Clusters from the last one in reading order, keeping the
				// glyphs of each in their visual order.
				for k1 := it.g1; k1 > it.g0; {
					c := sh.glyphs[k1-1].cluster
					k0 := k1 - 1
					for k0 > it.g0 && sh.glyphs[k0-1].cluster == c {
						k0--
					}
					ce := it.e
					if k1 < it.g1 {
						ce = int(sh.glyphs[k1].cluster)
					}
					o := sh.pos[c] - (pen + sh.pos[it.e] - sh.pos[ce])
					for _, g := range sh.glyphs[k0:k1] {
						add(g, o, sh.byteOff[g.cluster], true)
					}
					k1 = k0
				}
			}
			pen += sh.pos[it.e] - sh.pos[it.s]
		}
		if ell != nil {
			width += sh.pos[b] - sh.pos[w] + ell.pos[len(ell.runes)]
		}
	}
	if para.reorder {
		// Line breaking and ellipsisCut decide before glyphs are placed:
		// they bound the ink of a line that may be reordered by its ink in
		// reading order and by its advance plus its overhang. Reporting the
		// same bound keeps Fits, and a relayout at Paragraph.Width,
		// consistent with their decisions.
		over := sh.overhang(a, b)
		if t := sh.inkMax(a, b); t != noInk {
			inkR = max(inkR, t-origin)
		}
		if ell != nil {
			en := len(ell.runes)
			if e := ell.inkMax(0, en); e != noInk {
				inkR = max(inkR, sh.pos[b]-origin+e)
			}
			over = max(over, ell.overhang(0, en))
		}
		if over != noInk {
			inkR = max(inkR, width+over)
		}
	}
	l.Width = px(width)
	if inkR != noInk {
		l.InkLeft, l.InkRight = px(inkL), px(inkR)
	}
	if len(l.Glyphs) > 0 {
		l.GlyphLeft, l.GlyphRight = px(gl), px(gr)
	}
	return l
}

type visGlyph struct {
	sg          sglyph
	clusterByte int
	rtl         bool
	isEll       bool
	isContent   bool
}

func (sh *shaped) layoutPaddedLine(a, b, w int, ell *shaped, l *Line, levels []int8, para bidiPara) {
	g0, g1 := sh.gstart[a], sh.gstart[b]
	capCount := int(g1 - g0)
	if ell != nil {
		capCount += len(ell.glyphs)
	}
	entries := make([]visGlyph, 0, capCount)
	pushContent := func(g sglyph, rtl bool) {
		entries = append(entries, visGlyph{
			sg:          g,
			clusterByte: sh.byteOff[g.cluster],
			rtl:         rtl,
			isContent:   int(g.cluster) < w,
		})
	}
	pushEllipsis := func() {
		for _, g := range ell.glyphs {
			g.run = sh.base
			entries = append(entries, visGlyph{
				sg:          g,
				clusterByte: l.End,
				rtl:         l.RightToLeft,
				isEll:       true,
			})
		}
		l.ellipsis = uint16(min(len(ell.glyphs), math.MaxUint16))
	}
	if levels == nil {
		for _, g := range sh.glyphs[g0:g1] {
			pushContent(g, false)
		}
		if ell != nil {
			pushEllipsis()
		}
	} else {
		items := sh.lineItems(a, b, levels)
		itemLevels := make([]int8, len(items), len(items)+1)
		for i, it := range items {
			itemLevels[i] = it.level
		}
		if ell != nil {
			itemLevels = append(itemLevels, para.level)
		}
		for _, i := range visualOrder(itemLevels) {
			if i == len(items) {
				pushEllipsis()
				continue
			}
			it := items[i]
			if it.level&1 == 0 {
				for _, g := range sh.glyphs[it.g0:it.g1] {
					pushContent(g, false)
				}
			} else {
				for k1 := it.g1; k1 > it.g0; {
					c := sh.glyphs[k1-1].cluster
					k0 := k1 - 1
					for k0 > it.g0 && sh.glyphs[k0-1].cluster == c {
						k0--
					}
					for _, g := range sh.glyphs[k0:k1] {
						pushContent(g, true)
					}
					k1 = k0
				}
			}
		}
	}

	var visPen int64
	if levels != nil && l.RightToLeft && ell == nil {
		visPen = -(sh.pos[b] - sh.pos[w])
	}
	l.startPen = px(visPen)

	inkL, inkR := int64(math.MaxInt64), int64(noInk)
	gl, gr := int64(math.MaxInt64), int64(math.MinInt64)
	var last *faceRec
	lastRun := uint32(math.MaxUint32)
	glyphAdv := make([]lineGlyphAdv, 0, len(entries))

	emitGlyph := func(vg visGlyph, curPen, advL, advR, rawL, rawR int64) {
		g := vg.sg
		size := sh.size
		if int(g.run) < len(sh.styles) {
			size = sh.styles[g.run].size
		}
		x := curPen + int64(g.xoff)
		gl, gr = min(gl, x), max(gr, x, x+int64(g.adv))
		l.Glyphs = append(l.Glyphs, Glyph{
			Face: g.face.id, ID: g.id,
			X: px(x), Y: -px(int64(g.yoff)),
			Advance: px(int64(g.adv)), rtl: vg.rtl, Cluster: vg.clusterByte, Run: int(g.run), Size: float32(size),
		})
		glyphAdv = append(glyphAdv, lineGlyphAdv{left: px(advL), right: px(advR), rawLeft: px(rawL), rawRight: px(rawR)})
		if g.inkR != noInk {
			inkL = min(inkL, curPen+(g.inkL-g.pen))
			inkR = max(inkR, curPen+(g.inkR-g.pen))
		}
		if g.face != last || g.run != lastRun {
			last, lastRun = g.face, g.run
			fm := g.face.metrics(size)
			l.Ascent, l.Descent = max(l.Ascent, fm.Ascent), max(l.Descent, fm.Descent)
		}
	}

	for i := 0; i < len(entries); {
		if entries[i].isEll {
			curPen := visPen
			visPen += int64(entries[i].sg.adv)
			emitGlyph(entries[i], curPen, curPen, visPen, curPen, visPen)
			i++
			continue
		}
		i1 := i + 1
		for i1 < len(entries) && !entries[i1].isEll && entries[i1].isContent == entries[i].isContent && entries[i1].sg.run == entries[i].sg.run {
			i1++
		}
		r := int(entries[i].sg.run)
		var ps, pe int64
		var hasStart, hasEnd, startRTL, endRTL bool
		if r < len(sh.runPads) {
			rp := sh.runPads[r]
			ps, pe = rp.padStart, rp.padEnd
			for k := i; k < i1; k++ {
				c := int(entries[k].sg.cluster)
				if rp.firstStart >= 0 && c >= rp.firstStart && c < rp.firstEnd {
					hasStart, startRTL = true, entries[k].rtl
				}
				if rp.lastStart >= 0 && c >= rp.lastStart && c < rp.lastEnd {
					hasEnd, endRTL = true, entries[k].rtl
				}
			}
		}
		var padL, padR int64
		switch {
		case hasStart && hasEnd:
			rtl := startRTL
			if startRTL != endRTL {
				rtl = l.RightToLeft
			}
			if rtl {
				padL, padR = pe, ps
			} else {
				padL, padR = ps, pe
			}
		case hasStart:
			if startRTL {
				padR = ps
			} else {
				padL = ps
			}
		case hasEnd:
			if endRTL {
				padL = pe
			} else {
				padR = pe
			}
		}
		fragLeft := visPen
		visPen += padL
		for k := i; k < i1; k++ {
			curPen := visPen
			visPen += int64(entries[k].sg.adv)
			rawL, rawR := curPen, visPen
			advL, advR := rawL, rawR
			if k == i {
				advL = fragLeft
			}
			if k == i1-1 {
				advR = visPen + padR
			}
			emitGlyph(entries[k], curPen, advL, advR, rawL, rawR)
		}
		visPen += padR
		i = i1
	}

	l.hangingSpace = w < b
	l.extra = &lineExtra{glyphAdv: glyphAdv}

	origin := sh.pos[a]
	width := sh.pos[w] - origin
	if ell != nil {
		width += sh.pos[b] - sh.pos[w] + ell.pos[len(ell.runes)]
	}
	if para.reorder {
		over := sh.overhang(a, b)
		if t := sh.inkMax(a, b); t != noInk {
			inkR = max(inkR, t-origin)
		}
		if ell != nil {
			en := len(ell.runes)
			if e := ell.inkMax(0, en); e != noInk {
				inkR = max(inkR, sh.pos[b]-origin+e)
			}
			over = max(over, ell.overhang(0, en))
		}
		if over != noInk {
			inkR = max(inkR, width+over)
		}
	}
	l.Width = px(width)
	if inkR != noInk {
		l.InkLeft, l.InkRight = px(inkL), px(inkR)
	}
	if len(l.Glyphs) > 0 {
		l.GlyphLeft, l.GlyphRight = px(gl), px(gr)
	}
}

// lineItem is a level run of a line: glyphs [g0, g1) of runes [s, e) at
// one bidi embedding level.
type lineItem struct {
	g0, g1 int32
	s, e   int
	level  int8
}

// lineItems splits the glyphs of runes [a, b) into level runs, given the
// line's levels from lineLevels. A cluster takes the level of its first
// rune.
func (sh *shaped) lineItems(a, b int, levels []int8) []lineItem {
	var items []lineItem
	g1 := sh.gstart[b]
	for k := sh.gstart[a]; k < g1; {
		level := levels[int(sh.glyphs[k].cluster)-a]
		j := k + 1
		for j < g1 && levels[int(sh.glyphs[j].cluster)-a] == level {
			j++
		}
		s := a
		if len(items) > 0 {
			s = int(sh.glyphs[k].cluster)
			items[len(items)-1].e = s
		}
		items = append(items, lineItem{g0: k, g1: j, s: s, e: b, level: level})
		k = j
	}
	return items
}
