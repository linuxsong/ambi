package text

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unsafe"

	"github.com/go-text/typesetting/bidi"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
)

// tabWidth is the advance of a tab in spaces (no tab stops in v0).
const tabWidth = 4

const noInk = math.MinInt64

type shapeKey struct {
	s                   string
	size                float32 // before physical rounding for size-dependent fonts
	scale               float32
	w                   Weight
	mono                bool
	italic              bool
	boldText            bool
	fallbackRightToLeft bool
	lang                string // canonical
	family              string // canonical
	runs                string // encoded style runs ("" for plain text)
}

// sglyph is a shaped glyph. Horizontal geometry is kept in exact 26.6 units
// from the paragraph start so that line widths, ink extents and fit checks
// are computed identically when measuring and when building lines.
type sglyph struct {
	face       *faceRec
	id         uint32
	cluster    int32 // rune index of the cluster start
	adv        int32
	xoff, yoff int32
	run        uint32
	pen        int64 // pen position before this glyph
	inkL, inkR int64 // padded mask extent; inkR == noInk when no ink
}

// lineSeg is a UAX#14 segment: text up to a break opportunity.
type lineSeg struct {
	end        int32 // rune index after the segment
	contentEnd int32 // end without the hard line break characters
	hard       bool  // ends with a hard line break
}

// shaped is the style-dependent but width-independent shaping result of a
// paragraph. It is cached and shared by layouts at different widths.
type shaped struct {
	src     string
	runes   []rune
	byteOff []int // len n+1: byte offset of rune i
	glyphs  []sglyph
	gstart  []int32 // len n+1: first glyph whose cluster >= i
	pos     []int64 // len n+1: pen position at rune i (26.6)
	bound   []bool  // len n+1: grapheme and cluster boundary
	segs    []lineSeg
	// levels holds the bidi embedding level of every rune (after L1 at
	// paragraph ends) and paras the bidi paragraphs; both are nil when
	// every level is 0, as for text without right-to-left characters.
	levels  []int8
	paras   []bidiPara
	primary *faceRec
	size    float64
	base    uint32 // style index of the base style (len of the style runs)
	// styles holds the size and primary face of every style (index: style
	// run, base last), for per-run glyph sizes and line boxes.
	styles []styleInfo
	// runPads is nil unless at least one Run sets PadStart or PadEnd > 0.
	runPads []runPad
	// webFaces counts the faces only this result holds, for approxBytes.
	webFaces int
}

type runPad struct {
	firstStart, firstEnd int   // rune range [firstStart, firstEnd) of logical first visible cluster (-1 if none)
	lastStart, lastEnd   int   // rune range [lastStart, lastEnd) of logical last visible cluster (-1 if none)
	padStart, padEnd     int64 // 26.6 physical px
}

type styleInfo struct {
	size    float64
	primary *faceRec
	lang    string // canonical language tag ("": preferred languages)
}

type run struct {
	start, end int
	// The run's shaping context: the text between the hard line breaks
	// around it.
	ctxStart, ctxEnd int
	face             *faceRec
	script           language.Script
	style            uint32 // index of the style Run (len(runs) for the base style)
	level            int8   // bidi embedding level; odd runs are shaped right to left
	web              int32  // request of the single grapheme a web glyph draws (see webPlan); 0: none
}

func (fs *FontSystem) shapeCached(s string, st Style) *shaped {
	return fs.shapeRunsCached(s, nil, "", st)
}

func (fs *FontSystem) shapeRunsCached(s string, runs []Run, enc string, st Style) *shaped {
	if fs.closed || (fs.sfntFaceCount == 0 && !fs.system && !fs.hasWebGlyphProviderLocked()) {
		return nil
	}
	k := shapeKey{s, st.Size, st.Scale, st.Weight, st.Mono, st.Italic, st.BoldText, st.FallbackRightToLeft, st.Lang, st.Family, enc}
	if sh, ok := fs.shapes.get(k); ok {
		return sh
	}
	// A short slice of a document must only retain the bytes charged to
	// the caches. Share this copy with layout keys and line sources.
	k.s = strings.Clone(s)
	cgen := fs.configGen.Load()
	sh := fs.shape(k.s, runs, st)
	if fs.closed || sh == nil {
		return nil
	}
	if cgen == fs.configGen.Load() {
		fs.shapes.putSized(k, sh, sh.approxBytes()+len(enc))
	}
	return sh
}

func (sh *shaped) approxBytes() int {
	if sh == nil {
		return 0
	}
	return int(unsafe.Sizeof(*sh)) +
		len(sh.src) +
		cap(sh.runes)*int(unsafe.Sizeof(rune(0))) +
		cap(sh.byteOff)*int(unsafe.Sizeof(int(0))) +
		cap(sh.glyphs)*int(unsafe.Sizeof(sglyph{})) +
		cap(sh.gstart)*int(unsafe.Sizeof(int32(0))) +
		cap(sh.pos)*int(unsafe.Sizeof(int64(0))) +
		cap(sh.bound) +
		cap(sh.segs)*int(unsafe.Sizeof(lineSeg{})) +
		cap(sh.levels) +
		cap(sh.paras)*int(unsafe.Sizeof(bidiPara{})) +
		cap(sh.styles)*int(unsafe.Sizeof(styleInfo{})) +
		cap(sh.runPads)*int(unsafe.Sizeof(runPad{})) +
		sh.webFaces*int(unsafe.Sizeof(faceRec{}))
}

// shape itemizes s into runs by style, face coverage and script, shapes
// each run with HarfBuzz and records geometry and break opportunities.
// Graphemes a web glyph provider draws are resolved between itemizing and
// shaping, when fs.mu may be released (see webPlan.resolveLocked).
func (fs *FontSystem) shape(s string, styles []Run, st Style) *shaped {
	if fs.closed {
		return nil
	}
	fs.shapeCalls++
	// Size-dependent font features follow the logical size (ADR-008).
	scale := float64(st.Scale)
	baseLogical := float64(st.Size) / scale
	ch := fs.chainForSize(effectiveWeight(st.Weight, st.BoldText), effectiveFamily(st), st.Italic, st.Lang, baseLogical)
	if fs.closed {
		return nil
	}
	primary := fs.instance(ch.primary, baseLogical)
	if fs.closed || primary == nil && !fs.hasWebGlyphProviderLocked() {
		return nil
	}
	sh := &shaped{src: s, primary: primary, size: float64(normSize(st.Size)), base: uint32(len(styles))}
	sh.runes = make([]rune, 0, len(s))
	sh.byteOff = make([]int, 0, len(s)+1)
	for i, r := range s {
		sh.byteOff = append(sh.byteOff, i)
		sh.runes = append(sh.runes, r)
	}
	sh.byteOff = append(sh.byteOff, len(s))
	n := len(sh.runes)
	sh.levels, sh.paras = fs.bidiLevels(sh.runes, bidi.Neutral, st.FallbackRightToLeft)

	// Other control characters are shaped as spaces instead of .notdef
	// boxes. Hard line breaks are not shaped (see itemize).
	text := make([]rune, n)
	for i, r := range sh.runes {
		if !IsLineBreak(r) && unicode.IsControl(r) {
			r = ' '
		}
		text[i] = r
	}

	graph := make([]bool, n+1)
	// U+001C..U+001E end bidi paragraphs under P1. UAX #14 alone
	// would keep them in a single line, spanning two paragraph levels.
	segmentation := sh.runes
	if strings.ContainsAny(s, "\x1c\x1d\x1e") {
		segmentation = slices.Clone(sh.runes)
		for i, r := range segmentation {
			if r >= '\x1c' && r <= '\x1e' {
				segmentation[i] = '\u2029'
			}
		}
	}
	fs.seg.Init(segmentation)
	for it := fs.seg.GraphemeIterator(); it.Next(); {
		graph[it.Grapheme().Offset] = true
	}
	graph[n] = true
	for it := fs.seg.LineIterator(); it.Next(); {
		l := it.Line()
		end := l.Offset + len(l.Text)
		ce := contentEnd(sh.runes, l.Offset, end)
		sh.segs = append(sh.segs, lineSeg{end: int32(end), contentEnd: int32(ce), hard: ce < end})
	}

	// Runs are shaped at one em = upem (see shapeRun), which yields exact
	// positions in 26.6 font units (no hinting is applied, so shaping is
	// linear in size); cumulative pen positions are then scaled to pixels,
	// keeping widths proportional to fractional sizes.
	// Style run of every rune, and the fallback chain and logical size of
	// every style.
	styleOf := make([]uint32, n)
	chains := make([]*chain, len(styles)+1)
	logical := make([]float64, len(styles)+1)
	sh.styles = make([]styleInfo, len(styles)+1)
	for i, r := range styles {
		w := r.Weight
		if w == 0 {
			w = st.Weight
		}
		size := sh.size
		logical[i] = baseLogical
		if r.Size > 0 {
			size = float64(normSize(r.Size))
			logical[i] = float64(clampSize(r.Size)) / scale
		}
		lang := st.Lang
		if r.Lang != "" {
			lang = canonLang(r.Lang)
		}
		fam := st.Family
		if r.Family != "" {
			fam = canonFamily(r.Family)
		} else if r.Mono {
			fam = FontMonospace
		}
		chains[i] = fs.chainForSize(effectiveWeight(w, st.BoldText), fam, r.Italic || st.Italic, lang, logical[i])
		if fs.closed {
			return nil
		}
		sh.styles[i] = styleInfo{size, fs.instance(chains[i].primary, logical[i]), lang}
		if fs.closed {
			return nil
		}
	}
	chains[len(styles)] = ch
	logical[len(styles)] = baseLogical
	sh.styles[len(styles)] = styleInfo{sh.size, sh.primary, st.Lang}
	for i, ri := 0, 0; i < n; i++ {
		for ri < len(styles) && sh.byteOff[i] >= styles[ri].End {
			ri++
		}
		styleOf[i] = uint32(ri)
	}

	var pen int64
	web := fs.webPlanLocked(chains, sh.styles, st.Scale)
	defer web.unpin()
	if web == nil && primary == nil {
		return nil
	}
	items := fs.itemize(sh.runes, text, graph, styleOf, chains, logical, sh.levels, web)
	if fs.closed || web != nil && !web.resolveRuns(sh, items) {
		return nil
	}
	for _, r := range items {
		if r.web != 0 {
			sg := web.glyph(r, pen, sh.runes[r.start] == '\t')
			sh.glyphs = append(sh.glyphs, sg)
			pen += int64(sg.adv)
			continue
		}
		rec := r.face
		if fs.closed || rec == nil {
			return nil
		}
		info, gpos := fs.shapeRun(text, r, sh.styles[r.style].lang)
		size := sh.styles[r.style].size
		k := size / rec.upem // pixels per font unit
		track := tracking(rec, logical[r.style])
		toPx := func(v int64) int64 { return int64(math.Round(float64(v) * k)) }
		// Glyphs are stored in logical order. A right-to-left cluster keeps
		// its glyphs in visual order and draws them shifted by the
		// tracking, which then opens on its left: after it in reading order.
		if r.level&1 != 0 {
			logicalClusters(info, gpos)
		}
		// Match ColorGlyph's bitmap strike for ink measurement. SetPpem
		// clears the entire extents cache, so switch once per run.
		bitmap := rec.color == ColorBitmap && rec.ct == nil
		if bitmap {
			ppem := colorPpem(size)
			rec.face.SetPpem(ppem, ppem)
		}
		var sum int64 // 26.6 font units from the run start
		var spacing, shift int64
		for i, g := range info {
			cl := g.Cluster
			if track != 0 && (i == 0 || info[i-1].Cluster != cl) {
				// A zero-width cluster (e.g. ZWSP) has no spacing or RTL
				// offset. A base with trailing zero-width marks still does.
				advance := int64(gpos[i].XAdvance)
				for j := i + 1; j < len(info) && info[j].Cluster == cl; j++ {
					advance += int64(gpos[j].XAdvance)
				}
				spacing = 0
				if advance != 0 {
					spacing = track
				}
				if r.level&1 != 0 {
					shift = toPx(spacing)
				}
			}
			adv := int64(gpos[i].XAdvance)
			if sh.runes[cl] == '\t' {
				adv *= tabWidth
			}
			if i == len(info)-1 || info[i+1].Cluster != cl {
				adv += spacing // after the cluster's last glyph, so marks stay on their base
			}
			x0 := pen + toPx(sum)
			sum += adv
			sg := sglyph{face: rec, id: uint32(g.Glyph), cluster: int32(cl), adv: int32(pen + toPx(sum) - x0),
				xoff: int32(toPx(int64(gpos[i].XOffset)) + shift), yoff: int32(toPx(int64(gpos[i].YOffset))), pen: x0, inkR: noInk,
				run: r.style}
			if b, ok := glyphInkBox(rec, g.Glyph, size); ok {
				x := x0 + int64(sg.xoff)
				inkPad := int64(32)
				if rec.dw != nil || rec.ft != nil {
					// Grid-fitted native rasterizers can expand masks up to 1 px past
					// unhinted design bounds in addition to subpixel phase shift.
					inkPad = 96
				}
				sg.inkL = x + int64(b.x0)*64 - inkPad
				sg.inkR = x + int64(b.x1)*64 + inkPad
			}
			sh.glyphs = append(sh.glyphs, sg)
		}
		if bitmap {
			rec.face.SetPpem(0, 0)
		}
		pen += toPx(sum)
	}
	if web != nil {
		sh.webFaces = len(web.faces)
	}

	sh.gstart = make([]int32, n+1)
	sh.pos = make([]int64, n+1)
	sh.bound = make([]bool, n+1)
	r := 0
	for k, g := range sh.glyphs {
		for ; r <= int(g.cluster) && r <= n; r++ {
			sh.gstart[r], sh.pos[r] = int32(k), g.pen
		}
	}
	for ; r <= n; r++ {
		sh.gstart[r], sh.pos[r] = int32(len(sh.glyphs)), pen
	}
	for i := 0; i <= n; i++ {
		k := sh.gstart[i]
		// Hard line breaks have no glyphs.
		cluster := i == 0 || i == n || IsLineBreak(sh.runes[i]) || IsLineBreak(sh.runes[i-1]) ||
			(int(k) < len(sh.glyphs) && sh.glyphs[k].cluster == int32(i))
		sh.bound[i] = graph[i] && cluster
	}
	// A UAX #14 opportunity can fall inside a grapheme (e.g. a space
	// followed by a combining mark) or a ligature. Merge such segments
	// without changing the context used to shape a soft-wrapped line.
	sh.segs = slices.DeleteFunc(sh.segs, func(s lineSeg) bool {
		return !s.hard && !sh.bound[s.end]
	})
	sh.applyRunPads(styles, styleOf)
	return sh
}

func roundPad26_6(v float32) int64 {
	p := normPad(v)
	if p == 0 {
		return 0
	}
	return int64(math.Round(float64(p) * 64))
}

// applyRunPads adds each padded run's PadStart and PadEnd once to the 26.6
// positions of its logical first and last visible atomic clusters, leaving
// sh.pos monotonically non-decreasing and preserving unpadded runs verbatim.
func (sh *shaped) applyRunPads(styles []Run, styleOf []uint32) {
	hasPad := false
	for _, r := range styles {
		if normPad(r.PadStart) > 0 || normPad(r.PadEnd) > 0 {
			hasPad = true
			break
		}
	}
	if !hasPad {
		return
	}
	sh.runPads = make([]runPad, len(styles))
	for i, r := range styles {
		sh.runPads[i] = runPad{
			firstStart: -1,
			lastStart:  -1,
			padStart:   roundPad26_6(r.PadStart),
			padEnd:     roundPad26_6(r.PadEnd),
		}
	}
	n := len(sh.runes)
	for a := 0; a < n; {
		b := a + 1
		for b < n && !sh.bound[b] {
			b++
		}
		if !IsLineBreak(sh.runes[a]) && sh.gstart[a] < sh.gstart[b] {
			ri := int(styleOf[a])
			if ri < len(sh.runPads) && (sh.runPads[ri].padStart > 0 || sh.runPads[ri].padEnd > 0) {
				rp := &sh.runPads[ri]
				if rp.firstStart < 0 {
					rp.firstStart, rp.firstEnd = a, b
				}
				rp.lastStart, rp.lastEnd = a, b
			}
		}
		a = b
	}
	var cumShift int64
	for a := 0; a < n; {
		b := a + 1
		for b < n && !sh.bound[b] {
			b++
		}
		if IsLineBreak(sh.runes[a]) || sh.gstart[a] == sh.gstart[b] {
			for i := a; i < b; i++ {
				sh.pos[i] += cumShift
			}
			a = b
			continue
		}
		ri := int(styleOf[a])
		var ps, pe int64
		if ri < len(sh.runPads) {
			rp := &sh.runPads[ri]
			if a == rp.firstStart {
				ps = rp.padStart
			}
			if a == rp.lastStart {
				pe = rp.padEnd
			}
		}
		rtl := sh.levels != nil && sh.levels[a]&1 != 0
		padL, padR := ps, pe
		if rtl {
			padL, padR = pe, ps
		}
		g0, g1 := int(sh.gstart[a]), int(sh.gstart[b])
		sh.pos[a] += cumShift
		if !rtl || sh.glyphs[g1-1].cluster == int32(a) {
			for i := a + 1; i < b; i++ {
				sh.pos[i] += cumShift + padL
			}
			for k := g0; k < g1; k++ {
				g := &sh.glyphs[k]
				g.pen += cumShift + padL
				if g.inkR != noInk {
					g.inkL += cumShift + padL
					g.inkR += cumShift + padL
				}
			}
		} else {
			cLast := sh.glyphs[g1-1].cluster
			for i := a + 1; i < b; i++ {
				sh.pos[i] += cumShift + padR
			}
			for k := g0; k < g1; k++ {
				g := &sh.glyphs[k]
				shift := cumShift
				if g.cluster == cLast {
					shift += padR + padL
				} else if g.cluster > int32(a) {
					shift += padR
				}
				g.pen += shift
				if g.inkR != noInk {
					g.inkL += shift
					g.inkR += shift
				}
			}
		}
		cumShift += ps + pe
		a = b
	}
	sh.pos[n] += cumShift
}

// tracking returns the 'trak' tracking of a face at a logical size, in 26.6
// font units, which shape adds once per glyph cluster as CoreText does
// (ADR-008). A table with a single track (PingFang UI) is used as is, also
// like CoreText. Color faces are left out: CoreText also enlarges small
// emoji, which ambi does not do.
func tracking(r *faceRec, logical float64) int64 {
	if r.color != NoColor {
		return 0
	}
	return int64(math.Round(float64(r.face.Trak.Horiz.GetTracking(float32(logical), 0)) * 64))
}

// shapeRun shapes text[r.start:r.end], in language lang (a canonical tag),
// with text[r.ctxStart:r.ctxEnd] as context, in the direction of the run's
// bidi level (right-to-left glyphs come in visual order, see
// logicalClusters). Clusters are indexes in text. One
// em is upem in 26.6, so positions are 26.6 font units. HarfBuzz is called
// directly: go-text's shaping.HarfbuzzShaper drops the advance of glyphs
// whose outline extents are unavailable. The results are valid until the
// next call.
func (fs *FontSystem) shapeRun(text []rune, r run, lang string) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition) {
	rec := r.face
	if rec.hb == nil {
		// One HarfBuzz font per face: variable-font instances share a
		// *font.Font but not their variation coordinates.
		rec.hb = harfbuzz.NewFont(rec.face)
		rec.hb.XScale = int32(rec.upem) << 6
		rec.hb.YScale = rec.hb.XScale
	}
	if fs.hbBuf == nil {
		fs.hbBuf = harfbuzz.NewBuffer()
	} else {
		fs.hbBuf.Clear()
	}
	buf := fs.hbBuf
	buf.AddRunes(text[r.ctxStart:r.ctxEnd], r.start-r.ctxStart, r.end-r.start)
	buf.Props.Direction = harfbuzz.LeftToRight
	if r.level&1 != 0 {
		buf.Props.Direction = harfbuzz.RightToLeft // also mirrors brackets (L4)
	}
	buf.Props.Script = r.script
	buf.Props.Language = fs.shapingLanguage(r.script, lang)
	buf.Shape(rec.hb, nil)
	if r.ctxStart != 0 {
		for i := range buf.Info {
			buf.Info[i].Cluster += r.ctxStart
		}
	}
	return buf.Info, buf.Pos
}

// logicalClusters reorders the glyphs of a right-to-left run, which
// HarfBuzz returns in visual order (descending clusters), into logical
// cluster order. The glyphs of each cluster stay in visual order.
func logicalClusters(info []harfbuzz.GlyphInfo, pos []harfbuzz.GlyphPosition) {
	slices.Reverse(info)
	slices.Reverse(pos)
	for i := 0; i < len(info); {
		j := i + 1
		for j < len(info) && info[j].Cluster == info[i].Cluster {
			j++
		}
		slices.Reverse(info[i:j])
		slices.Reverse(pos[i:j])
		i = j
	}
}

// contentEnd strips one trailing hard line break (CR LF counts as one).
func contentEnd(runes []rune, start, end int) int {
	if end > start && IsLineBreak(runes[end-1]) {
		end--
		if runes[end] == '\n' && end > start && runes[end-1] == '\r' {
			end--
		}
	}
	return end
}

// IsLineBreak reports whether r forces a new line in paragraph layout.
func IsLineBreak(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
		return true
	}
	return false
}

// itemize splits text into runs of graphemes sharing a style, face, script
// and bidi level (levels: nil when all are 0). Graphemes are never split,
// so combining marks stay with their base (a grapheme takes the style and
// level of its first rune). Faces are the optical-size instances for the
// logical size of each style.
//
// Hard line breaks (IsLineBreak; CR LF is one grapheme) are left out of
// the runs, as Blink's control items, and end the runs and their shaping
// context: each line of text between them is itemized and shaped as if it
// were the whole text (ADR-094, D3483). So a paragraph shapes the same in
// a Layout of the whole text as on its own in Blocks, and a combining mark
// after a break starts a run instead of joining the previous one.
// Non-line-break control characters (such as \t or \x1f) are isolated into
// control-only runs (coalescing consecutive ones with matching style, face,
// and bidi level) and likewise terminate preceding shaping context so they
// never merge with neighboring marks or break run bounds.
//
// With a web plan, every grapheme the provider draws is a run of its own.
func (fs *FontSystem) itemize(raw, text []rune, graph []bool, styleOf []uint32, chains []*chain, logical []float64, levels []int8, web *webPlan) []run {
	var runs []run
	if web != nil {
		web.raw, web.graph = raw, slices.Clone(graph)
	}
	ctx, first := 0, 0 // start of the text after the last break, and its first run
	prevCtrl := false
	for a := 0; a < len(text); {
		b := a + 1
		for b < len(text) && !graph[b] {
			b++
		}
		if IsLineBreak(raw[a]) {
			for i := first; i < len(runs); i++ {
				runs[i].ctxEnd = a
			}
			ctx, first = b, len(runs)
			prevCtrl = false
			a = b
			continue
		}
		style := styleOf[a]
		var level int8
		if levels != nil {
			level = levels[a]
		}
		face := fs.instance(fs.faceFor(chains[style], text[a:b]), logical[style])
		var wr int32
		if web != nil {
			wr = web.route(face, text[a:b], a, style, level)
		}
		if fs.closed {
			return nil
		}
		if unicode.IsControl(raw[a]) {
			if !prevCtrl {
				for i := first; i < len(runs); i++ {
					runs[i].ctxEnd = a
				}
			}
			if k := len(runs) - 1; prevCtrl && k >= 0 && runs[k].face == face && runs[k].style == style && runs[k].level == level && runs[k].web|wr == 0 {
				runs[k].end = b
				runs[k].ctxEnd = b
			} else {
				runs = append(runs, run{
					start: a, end: b, ctxStart: a, ctxEnd: b,
					face: face, script: language.Latin, style: style, level: level, web: wr,
				})
			}
			ctx, first = b, len(runs)
			prevCtrl = true
			a = b
			continue
		}
		prevCtrl = false
		sc := graphemeScript(text[a:b])
		if k := len(runs) - 1; k >= first && runs[k].face == face && runs[k].style == style && runs[k].level == level && runs[k].web|wr == 0 &&
			(!strong(sc) || !strong(runs[k].script) || runs[k].script == sc) {
			runs[k].end = b
			if !strong(runs[k].script) {
				runs[k].script = sc
			}
		} else {
			runs = append(runs, run{start: a, end: b, ctxStart: ctx, face: face, script: sc, style: style, level: level, web: wr})
		}
		a = b
	}
	for i := first; i < len(runs); i++ {
		runs[i].ctxEnd = len(text)
	}
	for i := range runs {
		if !strong(runs[i].script) {
			runs[i].script = language.Latin
		}
	}
	return runs
}

// faceFor picks the first face covering every non-ignorable rune of the
// grapheme, then the first covering its base, then the primary face (which
// draws .notdef). Emoji go to the color emoji font first: text fonts such
// as DejaVu Sans cover many emoji in monochrome. Non-emoji graphemes and
// explicit text-presentation sequences (U+FE0E) skip color faces so they
// neither trigger color emoji cmap reads/loading nor accidentally match
// keycap base code points (ADR-053 stage 1, D2161).
func (fs *FontSystem) faceFor(ch *chain, g []rune) *faceRec {
	if fs.closed {
		return nil
	}
	preferEmoji, allowEmoji := classifyEmoji(g)
	var triedEmoji *faceRec
	if preferEmoji {
		if emoji := fs.emoji.pick(WeightRegular); emoji != nil {
			if fs.coversAll(emoji, g) {
				return emoji
			}
			if fs.closed {
				return nil
			}
			triedEmoji = emoji
		}
	}
	for _, f := range ch.faces {
		if f.color != NoColor && (!allowEmoji || f == triedEmoji) {
			continue
		}
		if fs.coversAll(f, g) {
			return f
		}
		if fs.closed {
			return nil
		}
	}
	if f := fs.fallbackFace(ch, g); f != nil {
		return f
	}
	if fs.closed {
		return nil
	}
	for _, r := range g {
		if ignorable(r) {
			continue
		}
		for _, f := range ch.faces {
			if f.color != NoColor && !allowEmoji {
				continue
			}
			if fs.hasRune(f, r) {
				return f
			}
			if fs.closed {
				return nil
			}
		}
		break
	}
	return ch.primary
}

// maxFallbackMisses bounds the graphemes remembered as having no CoreText
// fallback.
const maxFallbackMisses = 1024

// fallbackLocaleCT resolves the BCP 47 language tag passed to CoreText's
// per-grapheme fallback query, matching DirectWrite (fallbackLocaleDW),
// Fontconfig (fallbackLocaleFC), and HarfBuzz (shapingLanguage) (D4476).
func (fs *FontSystem) fallbackLocaleCT(ch *chain, g []rune) string {
	return fs.scriptLocaleTag(graphemeScript(g), ch.key.lang)
}

// fallbackFace asks CoreText which font draws g when no face of the chain
// covers it, registers that face (a synthetic oblique for italic chains)
// and inserts it before the Go fonts, so later text of the same script
// reuses it without asking again. Color fonts are left to the emoji face.
// The query starts from the system UI font of the chain's weight, slant and
// query size, as AppKit text in the system font does (ADR-008). The query
// language is resolved via fallbackLocaleCT / scriptLocaleTag so explicit run
// languages and FontSystem preferred languages behave consistently across
// CoreText, DirectWrite, Fontconfig, and HarfBuzz (ADR-010, D4476).
func (fs *FontSystem) fallbackFace(ch *chain, g []rune) *faceRec {
	if fs.directWrite {
		_, allowEmoji := classifyEmoji(g)
		return fs.fallbackFaceDW(ch, g, allowEmoji)
	}
	if !fs.coreText {
		if fs.fcFallbackEnabled() {
			_, allowEmoji := classifyEmoji(g)
			return fs.fallbackFaceFC(ch, g, allowEmoji)
		}
		return nil
	}
	if ch.misses[string(g)] {
		return nil
	}
	if ch.query == nil {
		size := float64(ch.key.query)
		if size == 0 {
			size = textOpticalSize
		}
		if ch.query = newCTQuery(ch.key.w, ch.key.italic, size); ch.query == nil {
			return nil
		}
	}
	ref, ok := ch.query.fallback(g, fs.fallbackLocaleCT(ch, g))
	var r *faceRec
	if ok && !ref.color {
		r = fs.register(&faceRec{family: ref.family, psName: ref.ps, weight: ch.key.w, path: ref.path, index: ref.index,
			wght: ref.wght, variable: ref.variable, omin: ref.omin, omax: ref.omax, italic: ref.italic,
			oblique: ch.key.italic && !ref.italic})
		if r == nil || r.id == 0 || containsFace(ch.faces, r) || !fs.coversAll(r, g) {
			r = nil
		}
		if fs.closed {
			return nil
		}
	}
	if r == nil {
		if ch.misses == nil || len(ch.misses) >= maxFallbackMisses {
			ch.misses = map[string]bool{}
		}
		ch.misses[string(g)] = true
		return nil
	}
	ch.faces = slices.Insert(ch.faces, ch.fallbackAt, r)
	ch.fallbackAt++
	return r
}

func (fs *FontSystem) coversAll(f *faceRec, g []rune) bool {
	if fs.closed || f == nil {
		return false
	}
	for _, r := range g {
		if !ignorable(r) && !fs.mapsRune(f, r) {
			return false
		}
		if fs.closed {
			return false
		}
	}
	return !fs.closed && fs.load(f) != nil
}

// nonASCIIBMPEmoji lists all non-ASCII BMP Unicode Emoji code points
// (excluding ASCII '#', '*', '0'-'9', which only become emoji with U+FE0F or
// U+20E3). Derived from Unicode UTS #51 Emoji property.
var nonASCIIBMPEmoji = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x00A9, 0x00A9, 1},
		{0x00AE, 0x00AE, 1},
		{0x203C, 0x203C, 1},
		{0x2049, 0x2049, 1},
		{0x2122, 0x2122, 1},
		{0x2139, 0x2139, 1},
		{0x2194, 0x2199, 1},
		{0x21A9, 0x21AA, 1},
		{0x231A, 0x231B, 1},
		{0x2328, 0x2328, 1},
		{0x23CF, 0x23CF, 1},
		{0x23E9, 0x23F3, 1},
		{0x23F8, 0x23FA, 1},
		{0x24C2, 0x24C2, 1},
		{0x25AA, 0x25AB, 1},
		{0x25B6, 0x25B6, 1},
		{0x25C0, 0x25C0, 1},
		{0x25FB, 0x25FE, 1},
		{0x2600, 0x2604, 1},
		{0x260E, 0x260E, 1},
		{0x2611, 0x2611, 1},
		{0x2614, 0x2615, 1},
		{0x2618, 0x2618, 1},
		{0x261D, 0x261D, 1},
		{0x2620, 0x2620, 1},
		{0x2622, 0x2623, 1},
		{0x2626, 0x2626, 1},
		{0x262A, 0x262A, 1},
		{0x262E, 0x262F, 1},
		{0x2638, 0x263A, 1},
		{0x2640, 0x2640, 1},
		{0x2642, 0x2642, 1},
		{0x2648, 0x2653, 1},
		{0x265F, 0x2660, 1},
		{0x2663, 0x2663, 1},
		{0x2665, 0x2666, 1},
		{0x2668, 0x2668, 1},
		{0x267B, 0x267B, 1},
		{0x267E, 0x267F, 1},
		{0x2692, 0x2697, 1},
		{0x2699, 0x2699, 1},
		{0x269B, 0x269C, 1},
		{0x26A0, 0x26A1, 1},
		{0x26A7, 0x26A7, 1},
		{0x26AA, 0x26AB, 1},
		{0x26B0, 0x26B1, 1},
		{0x26BD, 0x26BE, 1},
		{0x26C4, 0x26C5, 1},
		{0x26C8, 0x26C8, 1},
		{0x26CE, 0x26CF, 1},
		{0x26D1, 0x26D1, 1},
		{0x26D3, 0x26D4, 1},
		{0x26E9, 0x26EA, 1},
		{0x26F0, 0x26F5, 1},
		{0x26F7, 0x26FA, 1},
		{0x26FD, 0x26FD, 1},
		{0x2702, 0x2702, 1},
		{0x2705, 0x2705, 1},
		{0x2708, 0x270D, 1},
		{0x270F, 0x270F, 1},
		{0x2712, 0x2712, 1},
		{0x2714, 0x2714, 1},
		{0x2716, 0x2716, 1},
		{0x271D, 0x271D, 1},
		{0x2721, 0x2721, 1},
		{0x2728, 0x2728, 1},
		{0x2733, 0x2734, 1},
		{0x2744, 0x2744, 1},
		{0x2747, 0x2747, 1},
		{0x274C, 0x274C, 1},
		{0x274E, 0x274E, 1},
		{0x2753, 0x2755, 1},
		{0x2757, 0x2757, 1},
		{0x2763, 0x2764, 1},
		{0x2795, 0x2797, 1},
		{0x27A1, 0x27A1, 1},
		{0x27B0, 0x27B0, 1},
		{0x27BF, 0x27BF, 1},
		{0x2934, 0x2935, 1},
		{0x2B05, 0x2B07, 1},
		{0x2B1B, 0x2B1C, 1},
		{0x2B50, 0x2B50, 1},
		{0x2B55, 0x2B55, 1},
		{0x3030, 0x3030, 1},
		{0x303D, 0x303D, 1},
		{0x3297, 0x3297, 1},
		{0x3299, 0x3299, 1},
	},
}

// classifyEmoji reports whether g should prefer the color emoji face
// (preferEmoji: pictographs from U+1F000 on, flags, and U+FE0F) and whether
// color emoji faces may be consulted during chain fallback (allowEmoji:
// false for non-emoji text and any grapheme carrying U+FE0E).
func classifyEmoji(g []rune) (preferEmoji, allowEmoji bool) {
	base := rune(0)
	hasFE0F, hasKeycap := false, false
	for _, r := range g {
		switch {
		case r == 0xFE0E:
			return false, false
		case r == 0xFE0F:
			hasFE0F = true
		case r == 0x20E3:
			hasKeycap = true
		case base == 0 && !ignorable(r):
			base = r
		}
	}
	if base == 0 {
		return false, false
	}
	if base >= 0x1F000 && base <= 0x1FAFF {
		return true, true
	}
	if hasFE0F {
		return true, true
	}
	if hasKeycap && (base == '#' || base == '*' || (base >= '0' && base <= '9')) {
		return false, true
	}
	if base < 0x203C {
		return false, base == 0x00A9 || base == 0x00AE
	}
	return false, base <= 0x3299 && unicode.Is(nonASCIIBMPEmoji, base)
}

// ignorable runes (joiners, variation selectors, format controls) are
// handled by the shaper and must not force a fallback face.
func ignorable(r rune) bool {
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r)
}

func strong(s language.Script) bool {
	return s != language.Common && s != language.Inherited && s != language.Unknown
}

func graphemeScript(g []rune) language.Script {
	for _, r := range g {
		if s := language.LookupScript(r); strong(s) {
			return s
		}
	}
	return language.Common
}

var (
	langEN = language.NewLanguage("en")
	langJA = language.NewLanguage("ja")
	langKO = language.NewLanguage("ko")
)

// px converts 26.6 units to pixels. Every float geometry value is produced
// by this one conversion so that equal integers compare equal.
func px(v int64) float32 { return float32(float64(v) / 64) }

// inkMax returns the largest inkR of glyphs whose cluster is in [a, b).
func (sh *shaped) inkMax(a, b int) int64 {
	m := int64(noInk)
	for _, g := range sh.glyphs[sh.gstart[a]:sh.gstart[b]] {
		m = max(m, g.inkR)
	}
	return m
}

// trimmedEnd extends a line with [a, b), both legal boundaries. Only
// whole clusters made of spaces or tabs hang. If the entire addition
// hangs, reuse the previous end instead of rescanning earlier spaces.
func (sh *shaped) trimmedEnd(prev, a, b int) int {
	for b > a && (sh.runes[b-1] == ' ' || sh.runes[b-1] == '\t') {
		b--
	}
	if b == a {
		return prev
	}
	for !sh.bound[b] {
		b++
	}
	return b
}

// overhang returns how far the ink of glyphs whose cluster is in [a, b)
// extends past the right edge of their cluster (noInk: no ink). Unlike the
// ink edge it does not depend on where clusters are drawn: the advance of a
// line plus its overhang bounds the ink in any visual order.
func (sh *shaped) overhang(a, b int) int64 {
	m := int64(noInk)
	g1 := int(sh.gstart[b])
	for k := int(sh.gstart[a]); k < g1; {
		j := k + 1
		for j < len(sh.glyphs) && sh.glyphs[j].cluster == sh.glyphs[k].cluster {
			j++
		}
		right := sh.pos[len(sh.runes)]
		if j < len(sh.glyphs) {
			right = sh.pos[sh.glyphs[j].cluster]
		}
		for _, g := range sh.glyphs[k:j] {
			if g.inkR != noInk {
				m = max(m, g.inkR-right)
			}
		}
		k = j
	}
	return m
}

// fits applies the Fits rule to the line [a, ...) with advance up to rune w,
// absolute ink right edge ink and, for a line that may be reordered, the
// overhang over of its glyphs (noInk otherwise).
func (sh *shaped) fits(a, w int, ink, over int64, maxW float32) bool {
	adv := sh.pos[w] - sh.pos[a]
	if px(adv) > maxW || over != noInk && px(adv+over) > maxW {
		return false
	}
	return ink == noInk || px(ink-sh.pos[a]) <= maxW
}
