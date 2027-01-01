package text

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/go-text/typesetting/bidi"
	"github.com/go-text/typesetting/language"
	"golang.org/x/image/font/gofont/goregular"
)

// layoutDirect lays out s as a miss of LayoutRuns does, without the
// caches, so that every layout compared sees the current fallback chains.
func layoutDirect(fs *FontSystem, s string, runs []Run, st Style, opt LayoutOptions) *Paragraph {
	st, opt = st.normalize(), opt.normalize()
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.layoutShaped(fs.shape(s, runs, st), st, opt)
}

// clampRuns returns runs with End relative to the paragraph [ps, pe) and
// clamped to it. Shaping the paragraph with them styles it as runs style
// the whole text and gives its glyphs the indexes of runs as Glyph.Run.
func clampRuns(runs []Run, ps, pe int) []Run {
	if runs == nil {
		return nil
	}
	out := slices.Clone(runs)
	for i := range out {
		out[i].End = min(max(out[i].End-ps, 0), pe-ps)
	}
	return out
}

func short(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

// testItem is an item shape shapes with one HarfBuzz call, with byte
// offsets.
type testItem struct {
	start, end int
	face       *faceRec
	script     language.Script
	style      uint32
	level      int8
}

// testItems returns the items shape splits s into, as its preamble does.
func testItems(fs *FontSystem, s string, styles []Run, st Style) []testItem {
	st = st.normalize()
	fs.mu.Lock()
	defer fs.mu.Unlock()
	scale := float64(st.Scale)
	baseLogical := float64(st.Size) / scale
	ch := fs.chainForSize(effectiveWeight(st.Weight, st.BoldText), effectiveFamily(st), st.Italic, st.Lang, baseLogical)
	var runes []rune
	var off []int
	for i, r := range s {
		off = append(off, i)
		runes = append(runes, r)
	}
	off = append(off, len(s))
	n := len(runes)
	levels, _ := fs.bidiLevels(runes, bidi.Neutral, st.FallbackRightToLeft)
	text := make([]rune, n)
	for i, r := range runes {
		if !IsLineBreak(r) && unicode.IsControl(r) {
			r = ' '
		}
		text[i] = r
	}
	graph := make([]bool, n+1)
	segmentation := slices.Clone(runes)
	for i, r := range segmentation {
		if r >= '\x1c' && r <= '\x1e' {
			segmentation[i] = '\u2029'
		}
	}
	fs.seg.Init(segmentation)
	for it := fs.seg.GraphemeIterator(); it.Next(); {
		graph[it.Grapheme().Offset] = true
	}
	graph[n] = true
	styleOf := make([]uint32, n)
	chains := make([]*chain, len(styles)+1)
	logical := make([]float64, len(styles)+1)
	for i, r := range styles {
		w := r.Weight
		if w == 0 {
			w = st.Weight
		}
		size := float64(st.Size)
		if r.Size > 0 {
			size = float64(normSize(r.Size))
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
		logical[i] = size / scale
		chains[i] = fs.chainForSize(effectiveWeight(w, st.BoldText), fam, r.Italic || st.Italic, lang, logical[i])
	}
	chains[len(styles)] = ch
	logical[len(styles)] = baseLogical
	for i, ri := 0, 0; i < n; i++ {
		for ri < len(styles) && off[i] >= styles[ri].End {
			ri++
		}
		styleOf[i] = uint32(ri)
	}
	var items []testItem
	for _, r := range fs.itemize(runes, text, graph, styleOf, chains, logical, levels, nil) {
		items = append(items, testItem{off[r.start], off[r.end], r.face, r.script, r.style, r.level})
	}
	return items
}

// deepDiff describes the first difference of got from want, which have
// the same type, or returns "" when they are deeply equal.
func deepDiff(want, got any) string {
	if reflect.DeepEqual(want, got) {
		return ""
	}
	if d := firstDiff("", reflect.ValueOf(want), reflect.ValueOf(got)); d != "" {
		return d
	}
	return "a nil and an empty slice"
}

func firstDiff(path string, a, b reflect.Value) string {
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			if a.IsNil() != b.IsNil() {
				return path + ": one is nil"
			}
			return ""
		}
		return firstDiff(path, a.Elem(), b.Elem())
	case reflect.Struct:
		for i := range a.NumField() {
			if d := firstDiff(path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i)); d != "" {
				return d
			}
		}
	case reflect.Slice:
		if a.Len() != b.Len() {
			return fmt.Sprintf("%s: length %d, want %d", path, b.Len(), a.Len())
		}
		for i := range a.Len() {
			if d := firstDiff(fmt.Sprintf("%s[%d]", path, i), a.Index(i), b.Index(i)); d != "" {
				return d
			}
		}
	case reflect.String:
		if a.String() != b.String() {
			return fmt.Sprintf("%s: %q, want %q", path, short(b.String()), short(a.String()))
		}
	case reflect.Bool:
		if a.Bool() != b.Bool() {
			return fmt.Sprintf("%s: %v, want %v", path, b.Bool(), a.Bool())
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if a.Int() != b.Int() {
			return fmt.Sprintf("%s: %d, want %d", path, b.Int(), a.Int())
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if a.Uint() != b.Uint() {
			return fmt.Sprintf("%s: %d, want %d", path, b.Uint(), a.Uint())
		}
	case reflect.Float32, reflect.Float64:
		if a.Float() != b.Float() {
			return fmt.Sprintf("%s: %v, want %v", path, b.Float(), a.Float())
		}
	default:
		return path + ": cannot compare " + a.Kind().String()
	}
	return ""
}

// checkBlocks lays out s with NewBlocks and checks it exactly against the
// layout of each paragraph alone and of the whole string.
func checkBlocks(t *testing.T, fs *FontSystem, s string, runs []Run, st Style, opt LayoutOptions) *Blocks {
	t.Helper()
	// Lay out the whole string first, so that every layout compared sees
	// the fallback faces it adds to the chains.
	layoutDirect(fs, s, runs, st, blocksOptions(opt))
	b := fs.NewBlocks(s, runs, st, opt)
	if checkBlocksStructure(t, b) && checkParagraphs(t, fs, b, runs, st, opt) {
		compareWhole(t, fs, b, runs, st, opt)
	}
	return b
}

// paragraphStarts returns the byte offsets of the paragraphs of s: after
// each paragraph separator but a final one, CR LF counting as one.
func paragraphStarts(s string) []int {
	starts := []int{0}
	for i, r := range s {
		end := i + utf8.RuneLen(r)
		if !paragraphSeparator(r) || r == '\r' && end < len(s) && s[end] == '\n' || end == len(s) {
			continue
		}
		starts = append(starts, end)
	}
	return starts
}

// checkBlocksStructure checks the paragraphs of b and its totals.
func checkBlocksStructure(t *testing.T, b *Blocks) bool {
	t.Helper()
	var starts []int
	for k := range b.Paragraphs() {
		_, start, top := b.Paragraph(k)
		starts = append(starts, start)
		if top != float32(b.paras[k].top) {
			t.Errorf("Paragraph(%d) top %v, want %v", k, top, b.paras[k].top)
		}
	}
	if want := paragraphStarts(b.s); !slices.Equal(starts, want) {
		t.Errorf("%q: paragraphs start at %v, want %v", short(b.s), starts, want)
		return false
	}
	// Tops are exact sums of the line heights above (D3483).
	y, width, lines := 0.0, float32(0), 0
	for k := range b.paras {
		if b.paras[k].top != y {
			t.Errorf("paragraph %d top %v, want %v", k, b.paras[k].top, y)
		}
		p := b.paras[k].p
		for _, l := range p.Lines {
			y += float64(l.Height)
		}
		width = max(width, p.Width)
		lines += len(p.Lines)
	}
	if b.Height() != float32(y) || b.Width() != width || b.LineCount() != lines {
		t.Errorf("height %v, width %v, %d lines; want %v, %v, %d", b.Height(), b.Width(), b.LineCount(), float32(y), width, lines)
	}
	return !t.Failed()
}

// checkParagraphs checks that every paragraph of b is laid out exactly as
// its text alone (ADR-094 §3.8: shaping by paragraph is the reference).
// The layout of the paragraph with all runs clamped to it is LayoutRuns of
// the paragraph with the runs clipped to it, Glyph.Run mapped back to the
// runs of the whole text, uncached.
func checkParagraphs(t *testing.T, fs *FontSystem, b *Blocks, runs []Run, st Style, opt LayoutOptions) bool {
	t.Helper()
	for k := range b.Paragraphs() {
		p, ps, _ := b.Paragraph(k)
		pe := b.end(k)
		want := layoutDirect(fs, b.s[ps:pe], clampRuns(runs, ps, pe), st, blocksOptions(opt))
		if d := deepDiff(want, p); d != "" {
			t.Errorf("paragraph %d %q differs from its layout alone: %s", k, short(b.s[ps:pe]), d)
			return false
		}
	}
	return true
}

// compareWhole checks b against the layout of the whole string with
// LayoutRuns: the lines of every paragraph are exactly those of the whole
// string, shifted to the paragraph, and Lines places them exactly where
// the whole string has them (ADR-094 §3.8, D3483).
func compareWhole(t *testing.T, fs *FontSystem, b *Blocks, runs []Run, st Style, opt LayoutOptions) {
	t.Helper()
	s := b.Text()
	whole := layoutDirect(fs, s, runs, st, blocksOptions(opt))
	if whole.Truncated || whole.Width != b.Width() || whole.Height != b.Height() || whole.LineHeight != b.LineHeight() ||
		whole.Baseline != b.Baseline() || whole.EmptyRightToLeft != b.EmptyRightToLeft() || len(whole.Lines) != b.LineCount() {
		t.Errorf("%q: truncated %v, width %v, height %v, line height %v, baseline %v, empty line right to left %v, %d lines; whole string %v, %v, %v, %v, %v, %v, %d",
			short(s), false, b.Width(), b.Height(), b.LineHeight(), b.Baseline(), b.EmptyRightToLeft(), b.LineCount(),
			whole.Truncated, whole.Width, whole.Height, whole.LineHeight, whole.Baseline, whole.EmptyRightToLeft, len(whole.Lines))
		return
	}
	wl := 0
	// local is the top of line wl from its paragraph top: the sum of the
	// heights of the lines of the whole string above it in the paragraph.
	var local float64
	for bl := range b.Lines(0, len(s)) {
		where := fmt.Sprintf("paragraph %d %q line %d", bl.Paragraph, short(s[bl.Start:b.end(bl.Paragraph)]), bl.Index)
		if wl == len(whole.Lines) {
			t.Errorf("%s: past the %d lines of the whole string", where, wl)
			return
		}
		w := whole.Lines[wl]
		if bl.Index == 0 {
			local = 0
		} else {
			local += float64(whole.Lines[wl-1].Height)
		}
		if bl.Top != w.Top() || bl.Baseline != w.Baseline {
			t.Errorf("%s: top %v, baseline %v; whole string %v, %v", where, bl.Top, bl.Baseline, w.Top(), w.Baseline)
			return
		}
		// Paragraph top plus paragraph-local top is the whole string's sum
		// exactly within the range of layoutShaped (D3483).
		if pt := b.paras[bl.Paragraph].top; pt+local != w.top {
			t.Errorf("%s: paragraph top %v + %v, whole string top %v", where, pt, local, w.top)
			return
		}
		// The whole string's line relative to the paragraph.
		w.Start -= bl.Start
		w.End -= bl.Start
		w.top = local
		w.Baseline = float32(local) + w.above
		w.src = bl.Line.src
		w.Glyphs = slices.Clone(w.Glyphs)
		for i := range w.Glyphs {
			w.Glyphs[i].Cluster -= bl.Start
		}
		if d := deepDiff(&w, bl.Line); d != "" {
			t.Errorf("%s differs from line %d of the whole string: line%s", where, wl, d)
			return
		}
		wl++
	}
	if wl != len(whole.Lines) {
		t.Errorf("%q: Lines yields %d lines, the whole string has %d", short(s), wl, len(whole.Lines))
	}
}

// The functions below are copied from ui/textarea.go (areaLine,
// startShift, areaCaret, areaIndexAt, areaVertical, areaLineBounds) and
// ui/textedit.go (crossLine) at 09c41326, with the text package qualifier
// dropped. The Blocks queries replace them in stage 1b and must answer as
// they do on the layout of the whole text.

type refShift func(l *Line) float32

func (f refShift) of(l *Line) float32 {
	if f == nil {
		return 0
	}
	return f(l)
}

func refStartShift(width float32) refShift {
	return func(l *Line) float32 {
		if l.RightToLeft {
			return width - l.Width
		}
		return 0
	}
}

func refAreaLine(p *Paragraph, s string, i int, a Affinity) (line int, virtual bool) {
	if len(p.Lines) == 0 {
		return 0, true
	}
	if i == len(s) && !p.Truncated && p.Lines[len(p.Lines)-1].End < i {
		return len(p.Lines), true
	}
	for li := range p.Lines {
		l := &p.Lines[li]
		if i < l.Start {
			return max(0, li-1), false
		}
		last := li == len(p.Lines)-1
		if i < l.End || (i == l.End && (last || p.Lines[li+1].Start > i || a == AffinityBefore && l.CaretXAffinity(i, a) != l.CaretXAffinity(i, AffinityAfter))) {
			return li, false
		}
	}
	return len(p.Lines) - 1, false
}

func refAreaCaret(p *Paragraph, s string, i int, a Affinity, shift refShift) (x, y float32) {
	li, virtual := refAreaLine(p, s, i, a)
	if virtual {
		return shift.of(&Line{RightToLeft: p.EmptyRightToLeft}), p.Height
	}
	l := &p.Lines[li]
	return shift.of(l) + l.CaretXAffinity(i, a), l.Top()
}

func refAreaIndexAt(p *Paragraph, s string, x, y float32, shift refShift) (int, Affinity) {
	if len(p.Lines) == 0 || p.LineHeight <= 0 {
		return len(s), AffinityStrong
	}
	li := p.LineAt(y)
	if li < 0 {
		return 0, AffinityStrong
	}
	if li >= len(p.Lines) {
		return len(s), AffinityStrong
	}
	l := &p.Lines[li]
	i, a := l.IndexAtX(x - shift.of(l))
	if end := l.End; end > l.Start && end <= len(s) && s[end-1] == '\n' && i >= end {
		i, a = end-1, AffinityStrong
	}
	return i, a
}

func refClampSoftWrapEnd(p *Paragraph, s string, li, j int, ja Affinity) (int, Affinity) {
	if li < 0 || li >= len(p.Lines) {
		return j, ja
	}
	l := &p.Lines[li]
	if j != l.End || l.End <= l.Start || lineOwnsSoftEnd(p.Lines, li, ja) {
		return j, ja
	}
	if prev, pa, ok := l.MoveVisual(l.End, AffinityAfter, l.RightToLeft); ok && prev != l.End {
		return prev, pa
	}
	return max(l.Start, PrevGrapheme(s, l.End)), AffinityStrong
}

func refAreaVertical(p *Paragraph, s string, i int, a Affinity, dir int, shift refShift) (int, Affinity) {
	x, y := refAreaCaret(p, s, i, a, shift)
	li := p.LineAt(y) + dir
	if li < 0 {
		return 0, AffinityStrong
	}
	ny := y + float32(dir)*p.LineHeight + p.LineHeight/2
	if li < len(p.Lines) {
		ny = p.Lines[li].Top() + p.Lines[li].Height/2
	}
	j, ja := refAreaIndexAt(p, s, x, ny, shift)
	return refClampSoftWrapEnd(p, s, li, j, ja)
}

func refAreaLineBounds(p *Paragraph, s string, i int, a Affinity) (start, end int) {
	li, virtual := refAreaLine(p, s, i, a)
	if virtual {
		return len(s), len(s)
	}
	l := &p.Lines[li]
	end = l.End
	if end > l.Start && end <= len(s) && s[end-1] == '\n' {
		end--
	}
	return l.Start, end
}

func refCrossLine(p *Paragraph, s string, li int, right bool) (int, Affinity, bool) {
	l := &p.Lines[li]
	if right != l.RightToLeft {
		if li+1 < len(p.Lines) {
			return p.Lines[li+1].Start, AffinityStrong, true
		}
		if l.End < len(s) {
			return len(s), AffinityStrong, true
		}
		return 0, 0, false
	}
	if li == 0 {
		return 0, 0, false
	}
	prev := &p.Lines[li-1]
	if prev.End < l.Start {
		return prev.End, AffinityAfter, true
	}
	if i, a, ok := prev.MoveVisual(prev.End, AffinityAfter, prev.RightToLeft); ok && i != l.Start {
		return i, a, true
	}
	return PrevGrapheme(s, l.Start), AffinityStrong, true
}

// refVerticalLossy reports whether the y round trip of refAreaVertical
// loses the line: the caret line must come back from the caret y, and the
// target line from its middle. Lines no taller than the float32 step at
// their tops (2 px past 2^24 px; 16 px lines from about 2^27 px) can round
// to the same top, and LineAt gives the last of them, so areaVertical
// skips lines or even moves the wrong way there. Blocks.Vertical steps by
// line index (D3483).
func refVerticalLossy(p *Paragraph, s string, i int, a Affinity, dir int) bool {
	if len(p.Lines) == 0 {
		return false
	}
	li, virtual := refAreaLine(p, s, i, a)
	if virtual {
		li = len(p.Lines)
	}
	if _, y := refAreaCaret(p, s, i, a, nil); p.LineAt(y) != li {
		return true
	}
	if tl := li + dir; tl >= 0 && tl < len(p.Lines) {
		l := &p.Lines[tl]
		return p.LineAt(l.Top()+l.Height/2) != tl
	}
	return false
}

// refLineVertical moves the caret one line by index where the y round trip
// of refAreaVertical is lossy: to the start of the text above the first
// line, to its end below the last, else to the caret x on the target line
// with the line rule of refAreaIndexAt.
func refLineVertical(p *Paragraph, s string, i int, a Affinity, dir int, shift refShift) (int, Affinity) {
	x, _ := refAreaCaret(p, s, i, a, shift)
	li, virtual := refAreaLine(p, s, i, a)
	if virtual {
		li = len(p.Lines)
	}
	switch li += dir; {
	case li < 0:
		return 0, AffinityStrong
	case li >= len(p.Lines):
		return len(s), AffinityStrong
	}
	l := &p.Lines[li]
	j, ja := l.IndexAtX(x - shift.of(l))
	if end := l.End; end > l.Start && end <= len(s) && s[end-1] == '\n' && j >= end {
		j, ja = end-1, AffinityStrong
	}
	return refClampSoftWrapEnd(p, s, li, j, ja)
}

// assembleBlocks joins the paragraphs of b into one Paragraph with text
// offsets and the tops Lines gives, as the ui functions see the layout of a
// TextArea. first[k] is the index of the first line of paragraph k,
// first[len] the number of lines.
func assembleBlocks(b *Blocks) (ap *Paragraph, first []int) {
	ap = &Paragraph{Width: b.Width(), Height: b.Height(), LineHeight: b.LineHeight(), Baseline: b.Baseline(), EmptyRightToLeft: b.EmptyRightToLeft()}
	for bl := range b.Lines(0, len(b.s)) {
		if bl.Index == 0 {
			first = append(first, len(ap.Lines))
		}
		l := *bl.Line
		l.Glyphs = slices.Clone(l.Glyphs)
		for i := range l.Glyphs {
			l.Glyphs[i].Cluster += bl.Start
		}
		l.Start += bl.Start
		l.End += bl.Start
		l.top, l.Baseline = float64(bl.Top), bl.Baseline
		l.src = b.s
		ap.Lines = append(ap.Lines, l)
	}
	return ap, append(first, len(ap.Lines))
}

// checkBlocksQueries checks the queries of b against the ui functions they
// replace on its paragraphs assembled into one layout, lines placed at the
// origin and at the start edge of a field width wide. The y round trip of
// areaVertical must not be lossy (refVerticalLossy).
func checkBlocksQueries(t *testing.T, b *Blocks, width float32) {
	t.Helper()
	if n := blocksQueries(t, b, width); n != 0 {
		t.Errorf("%q: %d vertical moves where the y round trip loses the line; want none outside the duplicate tops fixture", short(b.Text()), n)
	}
}

// blocksQueries is checkBlocksQueries, Vertical checked by line index where
// the y round trip of areaVertical is lossy; it returns the number of such
// moves.
func blocksQueries(t *testing.T, b *Blocks, width float32) (lossy int) {
	t.Helper()
	s := b.Text()
	ap, first := assembleBlocks(b)
	line := func(k, li int) int { return first[k] + li }
	shifts := []refShift{nil, refStartShift(width)}
	affs := []Affinity{AffinityStrong, AffinityBefore, AffinityAfter}
	fails := 0
	fail := func(format string, args ...any) {
		t.Helper()
		if fails++; fails <= 10 {
			t.Errorf("%q: "+format, append([]any{short(s)}, args...)...)
		}
	}
	for i := 0; i <= len(s); i++ {
		k := b.ParagraphAt(i)
		if b.paras[k].start > i || i >= b.end(k) && i != len(s) {
			fail("ParagraphAt(%d) = %d: [%d, %d)", i, k, b.paras[k].start, b.end(k))
		}
		for _, a := range affs {
			k, li, v := b.LineOf(i, a)
			if wl, wv := refAreaLine(ap, s, i, a); line(k, li) != wl || v != wv {
				fail("LineOf(%d, %v) = line %d, %v; want %d, %v", i, a, line(k, li), v, wl, wv)
			}
			gs, ge := b.LineBounds(i, a)
			if ws, we := refAreaLineBounds(ap, s, i, a); gs != ws || ge != we {
				fail("LineBounds(%d, %v) = %d, %d; want %d, %d", i, a, gs, ge, ws, we)
			}
			for si, sh := range shifts {
				x, y := b.Caret(i, a, sh)
				if wx, wy := refAreaCaret(ap, s, i, a, sh); x != wx || y != wy {
					fail("shift %d: Caret(%d, %v) = %v, %v; want %v, %v", si, i, a, x, y, wx, wy)
				}
				for _, dir := range []int{-1, 1} {
					j, ja := b.Vertical(i, a, dir, sh)
					wj, wja := refAreaVertical(ap, s, i, a, dir, sh)
					if refVerticalLossy(ap, s, i, a, dir) {
						lossy++
						wj, wja = refLineVertical(ap, s, i, a, dir, sh)
					}
					if j != wj || ja != wja {
						fail("shift %d: Vertical(%d, %v, %d) = %d, %v; want %d, %v", si, i, a, dir, j, ja, wj, wja)
					}
				}
			}
		}
	}
	// Points inside the lines, and on both sides of each line top and of
	// the bottom: line boxes tile the text exactly.
	below := func(y float32) float32 { return math.Nextafter32(y, float32(math.Inf(-1))) }
	above := func(y float32) float32 { return math.Nextafter32(y, float32(math.Inf(1))) }
	ys := []float32{-1, below(0), 0, ap.Height + 1, ap.Height, below(ap.Height), above(ap.Height)}
	for _, l := range ap.Lines {
		y := l.Top()
		ys = append(ys, y, below(y), above(y), y+l.Height/4, y+l.Height/2, y+l.Height*3/4)
	}
	for _, y := range ys {
		k, li := b.LineAtY(y)
		if want := ap.LineAt(y); line(k, li) != want {
			fail("LineAtY(%v) = line %d; want %d", y, line(k, li), want)
		}
		switch pk := b.ParagraphAtY(y); {
		case y < 0 || y >= b.Height():
			if want := map[bool]int{true: -1, false: b.Paragraphs()}[y < 0]; pk != want {
				fail("ParagraphAtY(%v) = %d; want %d", y, pk, want)
			}
		case pk < 0 || pk >= b.Paragraphs() || pk != k:
			fail("ParagraphAtY(%v) = %d; want %d", y, pk, k)
		}
		for _, x := range []float32{-5, 0, 1.3, width / 3, width / 2, width - 0.7, width + 10} {
			for si, sh := range shifts {
				i, a := b.IndexAt(x, y, sh)
				if wi, wa := refAreaIndexAt(ap, s, x, y, sh); i != wi || a != wa {
					fail("shift %d: IndexAt(%v, %v) = %d, %v; want %d, %v", si, x, y, i, a, wi, wa)
				}
			}
		}
	}
	for k := range b.Paragraphs() {
		p, _, _ := b.Paragraph(k)
		for li := range p.Lines {
			for _, right := range []bool{false, true} {
				i, a, ok := b.CrossLine(k, li, right)
				if wi, wa, wok := refCrossLine(ap, s, line(k, li), right); i != wi || a != wa || ok != wok {
					fail("CrossLine(%d, %d, %v) = %d, %v, %v; want %d, %v, %v", k, li, right, i, a, ok, wi, wa, wok)
				}
			}
		}
	}
	// Lines against the selection loop of paintArea.
	var offs []int
	for i := range s {
		offs = append(offs, i)
	}
	offs = append(offs, len(s))
	if n := len(offs); n > 40 {
		for i := range 40 {
			offs[i] = offs[i*(n-1)/39]
		}
		offs = offs[:40]
	}
	for ai, a := range offs {
		for _, c := range offs[ai:] {
			var got, want []int
			for bl := range b.Lines(a, c) {
				p, start, _ := b.Paragraph(bl.Paragraph)
				al := &ap.Lines[line(bl.Paragraph, bl.Index)]
				if bl.Line != &p.Lines[bl.Index] || bl.Start != start || bl.Top != al.Top() || bl.Baseline != al.Baseline {
					fail("Lines(%d, %d): %+v", a, c, bl)
				}
				got = append(got, line(bl.Paragraph, bl.Index))
			}
			la, _ := refAreaLine(ap, s, a, AffinityStrong)
			lc, _ := refAreaLine(ap, s, c, AffinityStrong)
			for li := la; li <= lc && li < len(ap.Lines); li++ {
				want = append(want, li)
			}
			if !slices.Equal(got, want) {
				fail("Lines(%d, %d) = %v; want %v", a, c, got, want)
			}
		}
	}
	n := 0
	for range b.Lines(0, len(s)) {
		n++
		break
	}
	if n != 1 {
		fail("Lines yields after break")
	}
	return lossy
}

// blocksCases are texts laid out by NewBlocks in the equivalence tests,
// with style runs.
var blocksCases = []struct {
	name string
	s    string
	runs []Run
}{
	{"empty", "", nil},
	{"plain", "abc def", nil},
	{"paragraphs", "First paragraph here\nsecond one\nthird", nil},
	{"trailing", "abc\n", nil},
	{"consecutive", "\n\n\n", nil},
	{"blank lines", "a\n\n\nb\n\n", nil},
	{"separators", "a\r\nb\rc\u2029d\u0085e\x1cf\x1dg\x1eh", nil},
	{"cr lf", "\r\n\r\nx\r\n", nil},
	{"lone cr", "a\r", nil},
	{"cr then lf", "a\r\r\nb\n\r", nil},
	{"separator only", "\u2029", nil},
	{"nel", "x\u0085", nil},
	{"line breaks", "one\vtwo\fthree\u2028four\nfive\v", nil},
	{"final line break", "abc\v", nil},
	{"line breaks only", "\v\f\u2028", nil},
	{"combining", "e\u0301\u0302 n\u0303\na\u0308b\u20dd\n\u0301x", nil},
	{"emoji", "👩\u200d👩\u200d👧\u200d👦 family\n👍🏽 ok\n🏳️\u200d🌈", nil},
	{"long words", "Supercalifragilisticexpialidocious and more\nantidisestablishmentarianism", nil},
	{"spaces", "trailing spaces   \n   leading spaces\n \t \n\ttab", nil},
	{"punctuation", "Hello.\n“Quoted” text\n(paren) and 123\n- dash", nil},
	{"hebrew", "שלום עולם\nhello world\nשלום abc 123\n", nil},
	{"arabic", "مرحبا بالعالم\nabc مرحبا def\n(مرحبا) [abc]", nil},
	{"rtl then neutral", "שלום\n123\n", nil},
	{"rtl trailing", "שלום\n", nil},
	{"rtl line break", "שלום\v", nil},
	{"rtl paragraphs", "שלום\r\nעולם\u2029مرحبا\n\nعالم 12 34", nil},
	{"runs", "Bold start\nmixed line two\n\nthird para italic\nlast",
		[]Run{{End: 4, Weight: 700}, {End: 11}, {End: 16, Size: 34}, {End: 16, Italic: true}, {End: 30, Mono: true}, {End: 40, Italic: true}}},
	{"runs to the end", "one\ntwo\nthree\n", []Run{{End: 2}, {End: 14, Weight: 700}}},
	{"runs past the end", "one\ntwo", []Run{{End: 5, Size: 20}, {End: 100, Italic: true}}},
	{"run per paragraph", "aa\nbb\ncc", []Run{{End: 3, Weight: 700}, {End: 6, Italic: true}, {End: 8, Mono: true}}},
	{"runs bidi", "abc שלום\nשלום abc\nabc", []Run{{End: 6, Weight: 700}, {End: 20, Size: 30}}},
}

var blocksOpts = []LayoutOptions{{}, {MaxWidth: 160}, {MaxWidth: 40}, {MaxWidth: 40, BreakWords: true}, {MaxWidth: 160, LineHeight: 41}}

func TestBlocksEquivalence(t *testing.T) {
	for _, font := range []struct {
		name string
		new  func(testing.TB) *FontSystem
	}{{"go", newGoFS}, {"bidi", newBidiFS}} {
		t.Run(font.name, func(t *testing.T) {
			fs := font.new(t)
			for _, c := range blocksCases {
				t.Run(c.name, func(t *testing.T) {
					for _, st := range []Style{{Size: 26, Scale: 2}, {Size: 15, FallbackRightToLeft: true}} {
						for _, opt := range blocksOpts {
							b := checkBlocks(t, fs, c.s, c.runs, st, opt)
							if b.reshaped != b.Paragraphs() || b.rebroken != b.Paragraphs() {
								t.Errorf("%d paragraphs shaped, %d broken; want %d", b.reshaped, b.rebroken, b.Paragraphs())
							}
							if !t.Failed() {
								checkBlocksQueries(t, b, max(opt.MaxWidth, b.Width()))
							}
							if t.Failed() {
								t.Fatalf("%+v, %+v", st, opt)
							}
						}
					}
				})
			}
		})
	}
}

func TestBlocksSoftBreaksRespectGraphemes(t *testing.T) {
	const s = "A \u0301WWWW\nकिकि \u093fकिकि\r\nก้ก้ \u0e48ก้ก้"
	fs := newGoFS(t)
	st := Style{Size: 16}
	b := checkBlocks(t, fs, s, nil, st, LayoutOptions{})
	valid := GraphemeBoundaries(s)
	for _, width := range []float32{18, 1, 40} {
		for _, split := range []bool{false, true} {
			opt := LayoutOptions{MaxWidth: width, BreakWords: split}
			b.SetOptions(opt)
			if b.reshaped != b.Paragraphs() {
				t.Fatalf("width change reshaped paragraphs: %d calls", b.reshaped)
			}
			compareWhole(t, fs, b, nil, st, opt)
			for bl := range b.Lines(0, len(s)) {
				a, z := bl.Start+bl.Line.Start, bl.Start+bl.Line.End
				if !slices.Contains(valid, a) || !slices.Contains(valid, z) {
					t.Fatalf("%+v: line [%d,%d) %q splits a grapheme", opt, a, z, s[a:z])
				}
			}
		}
	}
}

// TestBlocksLineTops checks the line tops of Blocks against Layout of the
// whole text where adding float32 values would miss them (D3483): a long
// paragraph of mixed sizes at line height 17.3 below another paragraph,
// and 1 px lines below 2^24 px, where float32 steps are 2 px and the
// rounded tops of consecutive lines repeat. An edit above the long
// paragraph keeps its lines and their tops from its paragraph top.
func TestBlocksLineTops(t *testing.T) {
	fs := newGoFS(t)
	t.Run("mixed", func(t *testing.T) {
		const intro = "Intro BIG\vline two\n"
		const rep = "small BIG\vwords that wrap onto lines\vmid "
		s := intro + strings.Repeat(rep, 8) + "\nend"
		runs := []Run{{End: 6}, {End: 9, Size: 23.9}, {End: len(intro)}}
		for i := range 8 {
			at := len(intro) + i*len(rep)
			runs = append(runs, Run{End: at + 6}, Run{End: at + 9, Size: 20 + float32(i)*3.7}, Run{End: at + 37}, Run{End: at + 40, Size: 31.3})
		}
		st := Style{Size: 13}
		opt := LayoutOptions{Wrap: true, MaxWidth: 120, LineHeight: 17.3}
		b := checkBlocks(t, fs, s, runs, st, opt)
		if t.Failed() {
			return
		}
		checkBlocksQueries(t, b, max(opt.MaxWidth, b.Width()))
		// The fixture must test the rounding: float32 running sums and the
		// float32 paragraph top plus the float32 line top both miss some
		// of the tops.
		blk := &b.paras[1]
		if blk.top == 0 || len(blk.p.Lines) < 30 {
			t.Fatalf("paragraph 1 at %v with %d lines: want a long paragraph below another", blk.top, len(blk.p.Lines))
		}
		run, split := 0, 0
		acc := float32(blk.top)
		for bl := range b.Lines(len(intro), len(s)) {
			if bl.Paragraph != 1 {
				break
			}
			if acc != bl.Top {
				run++
			}
			if float32(blk.top)+bl.Line.Top() != bl.Top {
				split++
			}
			acc += bl.Line.Height
		}
		if run == 0 || split == 0 {
			t.Fatalf("%d tops differ from a float32 running sum, %d from the float32 paragraph top plus the line top: want some of each", run, split)
		}
		// Another line in the first paragraph moves the second without
		// breaking it again.
		at := strings.Index(s, "line two")
		s2 := s[:at] + "\v" + s[at:]
		runs2 := shiftRuns(runs, at, at, at+1)
		shaped, broken := b.reshaped, b.rebroken
		b.Update(s2, runs2, at, at, at+1)
		if b.reshaped-shaped != 1 || b.rebroken-broken != 1 {
			t.Errorf("%d paragraphs shaped, %d broken; want 1", b.reshaped-shaped, b.rebroken-broken)
		}
		if checkSame(t, b) {
			compareWhole(t, fs, b, runs2, st, opt)
			checkBlocksQueries(t, b, max(opt.MaxWidth, b.Width()))
		}
	})
	t.Run("duplicate tops", func(t *testing.T) {
		// Line height 1 at a 1/64 px base size makes 4096 px lines 2^18 px
		// tall: 66 of them put the next lines past 2^24 px. Every line is
		// at least 1 px tall and the text below 2^30 px, so tops are exact
		// float64 sums (D3483).
		big := strings.Repeat("M\v", 32) + "M\n" + strings.Repeat("M\v", 32) + "M\n"
		s := big + "a\va\va\na\va\va\va\na\na\na\va\va\v"
		runs := []Run{{End: len(big), Size: 4096}}
		st := Style{Size: 1.0 / 64}
		opt := LayoutOptions{LineHeight: 1}
		b := checkBlocks(t, fs, s, runs, st, opt)
		if t.Failed() {
			return
		}
		// Moving the caret across lines with the same rounded top must
		// step by line index, where the y round trip of areaVertical loses
		// the line (refVerticalLossy).
		if n := blocksQueries(t, b, b.Width()); n == 0 {
			t.Errorf("no vertical move loses the line in the y round trip: the fixture must test them")
		} else {
			t.Logf("%d vertical moves lose the line in the y round trip", n)
		}
		var prev float32
		lines, paras := 0, 0
		for bl := range b.Lines(0, len(s)) {
			if bl.Top == prev {
				if lines++; bl.Index == 0 {
					paras++
				}
			}
			prev = bl.Top
		}
		if b.Height() < 1<<24 || lines < 4 || paras == 0 {
			t.Fatalf("height %v; %d lines at the rounded top of the line before, %d of them first in their paragraph: want some of each", b.Height(), lines, paras)
		}
		// The virtual line after the final line break.
		last := b.Paragraphs() - 1
		n := len(b.paras[last].p.Lines)
		if k, li, v := b.LineOf(len(s), AffinityStrong); k != last || li != n || !v {
			t.Errorf("LineOf(end) = %d, %d, %v; want %d, %d, true", k, li, v, last, n)
		}
		if k, li := b.LineAtY(b.Height()); k != last || li != n {
			t.Errorf("LineAtY(height) = %d, %d; want %d, %d", k, li, last, n)
		}
		if _, y := b.Caret(len(s), AffinityStrong, nil); y != b.Height() {
			t.Errorf("Caret(end) y %v; want the height %v", y, b.Height())
		}
		for bl := range b.Lines(len(s), len(s)) {
			t.Errorf("Lines(end, end) yields %+v; want none", bl)
		}
	})
}

// TestBlocksFallback lays out text with fallback faces.
func TestBlocksFallback(t *testing.T) {
	fs := newSystemFS(t)
	for _, s := range []string{
		"中文测试，English mixed 日本語\n한국어 텍스트\n“引号”开头\n123 数字\n",
		"English first\n中文段落，标点。\n（括号）开头\n2026 年\nРусский\n“abc”",
		"🙂 emoji\n中文🙂\n",
	} {
		for _, opt := range blocksOpts {
			b := checkBlocks(t, fs, s, []Run{{End: 4, Lang: "ja"}}, Style{Size: 26, Scale: 2}, opt)
			if t.Failed() {
				t.Fatalf("%q, %+v", s, opt)
			}
			checkBlocksQueries(t, b, max(opt.MaxWidth, b.Width()))
		}
	}
}

// TestBlocksLeadingNeutral checks a paragraph opening with a neutral
// character (ADR-094 §3.8): the quote opening the second paragraph takes
// the script of the text after it, "abc", in the whole string as on its
// own, the separator ending the items (D3483). Without the separator it
// joins the Cyrillic item before it (UAX #24) and is shaped without
// kerning with the "a" after it, as it was across the separator before
// D3483: the system fonts of macOS show the difference.
func TestBlocksLeadingNeutral(t *testing.T) {
	const s = "Русский\n“abc”"
	const joined = "Русский“abc”"
	ps := strings.Index(s, "“")
	st := Style{Size: 26, Scale: 2}
	for _, font := range []struct {
		name string
		new  func(*testing.T) *FontSystem
	}{{"go", func(t *testing.T) *FontSystem { return newGoFS(t) }}, {"system", newSystemFS}} {
		t.Run(font.name, func(t *testing.T) {
			fs := font.new(t)
			whole := testItems(fs, s, nil, st)
			para := testItems(fs, s[ps:], nil, st)
			if len(whole) != 2 || whole[0].end != ps-1 || whole[0].script != language.Cyrillic || whole[1].start != ps || whole[1].script != language.Latin {
				t.Fatalf("whole-string items %v: want the Cyrillic item to end at the separator", whole)
			}
			if w := whole[1]; len(para) != 1 || para[0] != (testItem{w.start - ps, w.end - ps, w.face, w.script, w.style, w.level}) {
				t.Fatalf("paragraph items %v: want the last whole-string item %v", para, w)
			}
			b := checkBlocks(t, fs, s, nil, st, LayoutOptions{})
			if t.Failed() {
				return
			}
			q := strings.Index(joined, "“")
			if items := testItems(fs, joined, nil, st); len(items) != 2 || items[0].end != q+len("“") || items[0].script != language.Cyrillic {
				t.Fatalf("items %v without the separator: want the quote in the Cyrillic item", items)
			}
			p, _, _ := b.Paragraph(1)
			got := p.Lines[0].Glyphs[0]
			var want Glyph
			for _, g := range layoutDirect(fs, joined, nil, st, LayoutOptions{}).Lines[0].Glyphs {
				if g.Cluster == q {
					want = g
				}
			}
			t.Logf("quote Advance %v, %v in the Cyrillic item", got.Advance, want.Advance)
			if got.Face != want.Face || got.ID != want.ID {
				t.Errorf("quote glyph %v/%v, %v/%v in the Cyrillic item: want the same glyph", got.Face, got.ID, want.Face, want.ID)
			}
			// The system fonts of macOS kern the quote with the "a".
			if runtime.GOOS == "darwin" && font.name == "system" && got.Advance == want.Advance {
				t.Errorf("quote Advance %v, the same as in the Cyrillic item", got.Advance)
			}
		})
	}
}

// TestBlocksFixture lays out the text edit fixture (internal/loads/textedit)
// at three widths with the Go fonts and with the system fonts of the
// benchmarks.
func TestBlocksFixture(t *testing.T) {
	s := newDocument(1, 5000)
	sys, err := NewFontSystem(Options{System: true, Languages: []string{"zh-Hans"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, font := range []struct {
		name string
		fs   *FontSystem
	}{{"go", newGoFS(t)}, {"system", sys}} {
		for _, width := range []float32{1900, 700, 333} {
			t.Run(fmt.Sprintf("%s/%v", font.name, width), func(t *testing.T) {
				b := checkBlocks(t, font.fs, s, nil, Style{Size: 26, Scale: 2}, LayoutOptions{MaxWidth: width})
				t.Logf("%d paragraphs, %d lines, height %v", b.Paragraphs(), b.LineCount(), b.Height())
			})
		}
	}
	// The queries on a part of it.
	part := newDocument(1, 40)
	b := checkBlocks(t, sys, part, nil, Style{Size: 26, Scale: 2}, LayoutOptions{MaxWidth: 700})
	checkBlocksQueries(t, b, 700)
}

// breakSegments returns the byte ranges of the text between the hard line
// breaks of s (CR LF being one break).
func breakSegments(s string) [][2]int {
	var segs [][2]int
	a := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if !IsLineBreak(r) {
			i += n
			continue
		}
		segs = append(segs, [2]int{a, i})
		if r == '\r' && strings.HasPrefix(s[i+1:], "\n") {
			n++
		}
		i += n
		a = i
	}
	return append(segs, [2]int{a, len(s)})
}

// glyphKeys describes the glyphs of the lines of p with clusters in [a, b),
// relative to a, without their positions, sorted.
func glyphKeys(p *Paragraph, a, b int) []string {
	var keys []string
	for _, l := range p.Lines {
		for _, g := range l.Glyphs {
			if g.Cluster >= a && g.Cluster < b {
				keys = append(keys, fmt.Sprintf("%d %v %v %v %v %d %v", g.Cluster-a, g.Face, g.ID, g.Advance, g.Y, g.Run, g.Size))
			}
		}
	}
	slices.Sort(keys)
	return keys
}

// byteLevels returns the bidi level of the rune at each byte of s.
func byteLevels(fs *FontSystem, s string, st Style) []int8 {
	fs.mu.Lock()
	levels, _ := fs.bidiLevels([]rune(s), bidi.Neutral, st.normalize().FallbackRightToLeft)
	fs.mu.Unlock()
	out := make([]int8, len(s))
	ri := 0
	for i, r := range s {
		for j := i; j < i+utf8.RuneLen(r); j++ {
			if levels != nil {
				out[j] = levels[ri]
			}
		}
		ri++
	}
	return out
}

// checkHardBreaks checks the layout of s at hard line breaks (D3483): the
// breaks end the items and have no glyphs, a combining mark after a break
// keeps its glyph, the text between two breaks is itemized and shaped as
// on its own unless its bidi levels differ (they reset only at paragraph
// separators), soft wraps leave the glyphs as shaped, and NewBlocks equals
// the whole string exactly.
func checkHardBreaks(t *testing.T, fs *FontSystem, s string, runs []Run, st Style) {
	t.Helper()
	items := testItems(fs, s, runs, st)
	for _, it := range items {
		if strings.IndexFunc(s[it.start:it.end], IsLineBreak) >= 0 {
			t.Errorf("%q: item [%d, %d) holds a hard line break", short(s), it.start, it.end)
		}
	}
	whole := layoutDirect(fs, s, runs, st, LayoutOptions{})
	for _, l := range whole.Lines {
		for _, g := range l.Glyphs {
			if r, _ := utf8.DecodeRuneInString(s[g.Cluster:]); IsLineBreak(r) {
				t.Errorf("%q: glyph %v at the line break at %d", short(s), g.ID, g.Cluster)
			}
		}
	}
	levels := byteLevels(fs, s, st)
	for _, seg := range breakSegments(s) {
		a, b := seg[0], seg[1]
		if r, _ := utf8.DecodeRuneInString(s[a:]); a < b && unicode.In(r, unicode.Mn, unicode.Me) && len(glyphKeys(whole, a, a+1)) == 0 {
			t.Errorf("%q: no glyph for the mark %U at %d", short(s), r, a)
		}
		var in []testItem
		for _, it := range items {
			if it.start >= a && it.end <= b {
				in = append(in, testItem{it.start - a, it.end - a, it.face, it.script, it.style, it.level})
			}
		}
		segRuns := clampRuns(runs, a, b)
		if alone := testItems(fs, s[a:b], segRuns, st); !slices.Equal(in, alone) {
			if slices.Equal(levels[a:b], byteLevels(fs, s[a:b], st)) {
				t.Errorf("%q: items of %q %v, want those of it alone %v", short(s), s[a:b], in, alone)
			}
			continue
		}
		alone := layoutDirect(fs, s[a:b], segRuns, st, LayoutOptions{})
		if got, want := glyphKeys(whole, a, b), glyphKeys(alone, 0, b-a); !slices.Equal(got, want) {
			t.Errorf("%q: glyphs of %q\n%v\nwant those of it alone\n%v", short(s), s[a:b], got, want)
		}
	}
	for _, opt := range []LayoutOptions{{}, {MaxWidth: 40}, {MaxWidth: 25, BreakWords: true}} {
		// Cold, then warm.
		p := fs.LayoutRuns(s, runs, st, opt)
		if d := deepDiff(layoutDirect(fs, s, runs, st, opt), p); d != "" {
			t.Errorf("%q, %+v: LayoutRuns differs: %s", short(s), opt, d)
		}
		if fs.LayoutRuns(s, runs, st, opt) != p {
			t.Errorf("%q, %+v: LayoutRuns not cached", short(s), opt)
		}
		// Soft wraps do not split items.
		if got, want := glyphKeys(p, 0, len(s)), glyphKeys(whole, 0, len(s)); !slices.Equal(got, want) {
			t.Errorf("%q, %+v: glyphs\n%v\nwant those of the unwrapped text\n%v", short(s), opt, got, want)
		}
		b := checkBlocks(t, fs, s, runs, st, opt)
		if !t.Failed() {
			checkBlocksQueries(t, b, max(opt.MaxWidth, b.Width()))
		}
	}
}

// hardBreakCases are texts with combining marks after hard line breaks,
// at most 40 bytes long, with style runs.
var hardBreakCases = []struct {
	name string
	s    string
	runs []Run
}{
	{"lf", "ab\n\u0301cd", nil},
	{"cr lf", "ab\r\n\u0301cd\r\n\u0302", nil},
	{"lone cr", "ab\r\u0301cd", nil},
	{"line breaks", "a\v\u0301b\f\u0302c\u2028\u0303d", nil},
	{"separators", "a\u2029\u0301b\u0085\u0302c\x1c\u0303d\x1e\u0304", nil},
	{"consecutive", "a\n\n\u0301\v\v\u0302\r\n\r\n\u0303", nil},
	{"trailing", "a\u0301\n\u0302\v\u0303\n", nil},
	{"at the start", "\u0301a\v", nil},
	{"enclosing", "x\v\u20dd\n\u20dd", nil},
	{"spaces", "a \u0301b\n \u0302c", nil},
	{"hebrew", "שלום\n\u05b8עולם\v\u05bcשלום", nil},
	{"arabic", "مرحبا\n\u064eبالعالم\v\u064eعالم", nil},
	{"arabic joining", "بب\vبب\u2028ببب", nil},
	{"isolate", "ab \u2067שלום\v\u05b4עולם\u2069 cd", nil},
	{"rtl paragraph", "שלום ab\v\u0301cd", nil},
	// The last lines are not taller than 1.5 base lines, where areaVertical
	// stays in the line instead of going to the end.
	{"style at the mark", "ab\n\u0301cd\v\u0302ef\ngh", []Run{{End: 3, Weight: 700}, {End: 8, Mono: true}, {End: 12, Size: 34}}},
	{"run across", "ab\n\u0301cd\v\u0302ef", []Run{{End: 1}, {End: 11, Italic: true}}},
	{"run across rtl", "שלום\v\u05b8עולם\vab", []Run{{End: 2}, {End: 13, Size: 34}}},
}

// TestHardBreakMarks checks the layout at hard line breaks (D3483), where
// combining marks after \v used to be dropped with the break.
func TestHardBreakMarks(t *testing.T) {
	for _, font := range []struct {
		name string
		new  func(*testing.T) *FontSystem
	}{
		{"go", func(t *testing.T) *FontSystem { return newGoFS(t) }},
		{"bidi", func(t *testing.T) *FontSystem { return newBidiFS(t) }},
		{"system", newSystemFS},
	} {
		t.Run(font.name, func(t *testing.T) {
			fs := font.new(t)
			for _, c := range hardBreakCases {
				t.Run(c.name, func(t *testing.T) {
					for _, st := range []Style{{Size: 26, Scale: 2}, {Size: 15, FallbackRightToLeft: true}} {
						checkHardBreaks(t, fs, c.s, c.runs, st)
						if t.Failed() {
							t.Fatalf("%+v", st)
						}
					}
				})
			}
		})
	}
}

// TestHardBreakMarksNewFont lays out a mark after a break in a family
// registered later: the layouts cached before are dropped, and the mark
// takes the new face.
func TestHardBreakMarksNewFont(t *testing.T) {
	fs := newGoFS(t)
	const s = "ab\v\u0301cd\n\u0302ef"
	runs := []Run{{End: 3}, {End: len(s), Family: "Marks Sans"}}
	st := Style{Size: 26, Scale: 2}
	before := fs.LayoutRuns(s, runs, st, LayoutOptions{})
	gen := fs.Generation()
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: "Marks Sans", weight: 400, fsSel: 0x0040})
	if _, err := fs.RegisterFont(data); err != nil {
		t.Fatal(err)
	}
	if fs.Generation() == gen {
		t.Fatal("registering a font left the generation")
	}
	after := fs.LayoutRuns(s, runs, st, LayoutOptions{})
	if after == before {
		t.Fatal("the layout cached before the new font is still returned")
	}
	mark := func(p *Paragraph) Glyph {
		for _, g := range p.Lines[1].Glyphs {
			if g.Cluster == 3 {
				return g
			}
		}
		t.Fatalf("no glyph for the mark after the break: %+v", p.Lines[1].Glyphs)
		return Glyph{}
	}
	if mark(after).Face == mark(before).Face {
		t.Errorf("mark face %v: want the new face", mark(after).Face)
	}
	checkHardBreaks(t, fs, s, runs, st)
}

func TestBlocksCaretLine(t *testing.T) {
	fs := newGoFS(t)
	s := "first wrapped line with words\nbig run here\n"
	runs := []Run{
		{End: len("first wrapped line with words\nbig ")},
		{End: len("first wrapped line with words\nbig run"), Size: 28},
	}
	b := fs.NewBlocks(s, runs, Style{Size: 14}, LayoutOptions{MaxWidth: 90})
	bounds := GraphemeBoundaries(s)
	for _, off := range bounds {
		for _, aff := range []Affinity{AffinityStrong, AffinityBefore, AffinityAfter} {
			top, h := b.CaretLine(off, aff)
			_, wantY := b.Caret(off, aff, nil)
			if top != wantY {
				t.Fatalf("CaretLine(%d, %v) top = %v, want %v", off, aff, top, wantY)
			}
			k, li, virtual := b.LineOf(off, aff)
			wantH := b.LineHeight()
			if !virtual {
				p, _, _ := b.Paragraph(k)
				wantH = p.Lines[li].Height
			}
			if h != wantH {
				t.Fatalf("CaretLine(%d, %v) height = %v, want %v", off, aff, h, wantH)
			}
		}
	}
}

func TestBlocksVerticalAtSoftWrapStaysOnTargetLine(t *testing.T) {
	fs := newGoFS(t)
	cases := []struct {
		name  string
		text  string
		width float32
	}{
		{"wider_last_wrapped_line", strings.Repeat("123456789 ", 12) + "42", 180},
		{"short_words", "abc def ghi jkl", 40},
		{"mixed_bidi", "abc שלום עולם def ghi", 90},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := fs.NewBlocks(tc.text, nil, Style{Size: 14, Mono: true}, LayoutOptions{MaxWidth: tc.width})
			if b.LineCount() < 3 {
				t.Fatalf("expected >= 3 wrapped lines, got %d", b.LineCount())
			}
			// Stepping up from the end with an oversized goalX must visit every visual
			// line in strictly decreasing order rather than bouncing back at a soft wrap.
			goalX := tc.width + 500
			pos, aff := len(tc.text), AffinityStrong
			_, prevLine, _ := b.LineOf(pos, aff)
			for step := 0; prevLine > 0; step++ {
				if step > b.LineCount()+2 {
					t.Fatalf("vertical upward sweep stuck at pos=%d line=%d", pos, prevLine)
				}
				nextPos, nextAff := b.VerticalAt(pos, aff, -1, goalX, nil)
				_, nextLine, virtual := b.LineOf(nextPos, nextAff)
				if virtual || nextLine != prevLine-1 {
					t.Fatalf("Up from (pos=%d line=%d) landed on (pos=%d aff=%v line=%d virtual=%v), want line %d",
						pos, prevLine, nextPos, nextAff, nextLine, virtual, prevLine-1)
				}
				pos, aff, prevLine = nextPos, nextAff, nextLine
			}
			// Stepping back down with the same goalX must visit every line and return to len(text).
			for prevLine < b.LineCount()-1 {
				nextPos, nextAff := b.VerticalAt(pos, aff, 1, goalX, nil)
				_, nextLine, virtual := b.LineOf(nextPos, nextAff)
				if virtual || nextLine != prevLine+1 {
					t.Fatalf("Down from (pos=%d line=%d) landed on (pos=%d aff=%v line=%d virtual=%v), want line %d",
						pos, prevLine, nextPos, nextAff, nextLine, virtual, prevLine+1)
				}
				pos, aff, prevLine = nextPos, nextAff, nextLine
			}
			if pos != len(tc.text) {
				t.Fatalf("Down sweep ended at pos=%d, want %d", pos, len(tc.text))
			}
		})
	}
}

func TestParagraphAroundBoundsAndUTF8(t *testing.T) {
	for _, tc := range []struct {
		name      string
		s         string
		i         int
		wantStart int
		wantEnd   int
	}{
		{"empty-zero", "", 0, 0, 0},
		{"empty-neg", "", -5, 0, 0},
		{"empty-over", "", 5, 0, 0},
		{"neg-index", "ab\ncd", -3, 0, 3},
		{"over-index", "ab\ncd", 99, 3, 5},
		{"after-trailing-lf", "ab\n", 3, 3, 3},
		{"after-trailing-lf-over", "ab\n", 10, 3, 3},
		{"crlf-on-cr", "ab\r\ncd", 2, 0, 4},
		{"crlf-on-lf", "ab\r\ncd", 3, 0, 4},
		{"nel-start", "a\u0085b", 1, 0, 3},
		{"nel-mid", "a\u0085b", 2, 0, 3},
		{"nel-after", "a\u0085b", 3, 3, 4},
		{"ps-start", "a\u2029b", 1, 0, 4},
		{"ps-mid1", "a\u2029b", 2, 0, 4},
		{"ps-mid2", "a\u2029b", 3, 0, 4},
		{"ps-after", "a\u2029b", 4, 4, 5},
		{"cjk-mid-bytes", "中文\u2029测试", 4, 0, 9},
		{"invalid-cont-leading", "\x80\x80\nxy", 2, 0, 3},
		{"invalid-cont-after-lf", "\n\x80\x80", 2, 1, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotStart, gotEnd := ParagraphAround(tc.s, tc.i)
			if gotStart != tc.wantStart || gotEnd != tc.wantEnd {
				t.Fatalf("ParagraphAround(%q, %d) = (%d, %d), want (%d, %d)",
					tc.s, tc.i, gotStart, gotEnd, tc.wantStart, tc.wantEnd)
			}
		})
	}
	if end := paragraphEnd("a\u2029b", 2); end != 4 {
		t.Fatalf("paragraphEnd mid-separator = %d, want 4", end)
	}
	if end := paragraphEnd("a\nb", -10); end != 2 {
		t.Fatalf("paragraphEnd negative index = %d, want 2", end)
	}
	if end := paragraphEnd("a\nb", 99); end != 3 {
		t.Fatalf("paragraphEnd over index = %d, want 3", end)
	}
}
