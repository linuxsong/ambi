package ui

import (
	"cmp"
	"container/heap"
	"fmt"
	"slices"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// decoCache keeps an editor's resolved decorations for one text during one
// frame.
type decoCache struct {
	gen           uint64
	text          string
	raw           []Decoration
	segs          []Decoration
	presentedText string
	presentedSegs []Decoration
	hasPresented  bool
	reported      string // text whose invalid decorations were last reported
}

// editorDecorations returns the decorations of the committed text t of
// editor n as sorted, non-overlapping segments. The application's function
// runs at most once per frame and text.
func (w *windowRuntime) editorDecorations(n *node, t string) []Decoration {
	if n.tf.editor == nil {
		return nil
	}
	return w.decorationsFor(n.id, t, n.tf.editor.decorations)
}

func (w *windowRuntime) decorationsFor(id, t string, fn func(string) []Decoration) []Decoration {
	if fn == nil || t == "" || id == "" {
		return nil
	}
	st := w.state(id)
	c := st.deco
	if c == nil {
		c = &decoCache{}
		st.deco = c
		w.decoIDs = append(w.decoIDs, id)
	}
	if !w.building && c.hasPresented && c.presentedText == t {
		return c.presentedSegs
	}
	if !w.verifying() && c.gen == w.gen && c.text == t {
		if p := w.verify; p != nil && !p.replaying {
			_ = verifyPureValue(w, "decorations:"+id+":"+t, func() []Decoration { return c.raw })
		}
		return c.segs
	}
	raw := verifyPureValue(w, "decorations:"+id+":"+t, func() []Decoration { return fn(t) })
	ds, bad := validDecorations(t, raw)
	if bad != "" && c.reported != t {
		c.reported = t
		if !w.verifying() {
			err := fmt.Errorf("ui: Editor %q: %s", id, bad)
			if w.building || w.interPass != nil || w.inProduceFrame() {
				w.deferError(err)
			} else {
				w.app.reportError(err)
			}
		}
	}
	nextSegs := decorationSegments(ds)
	if !slices.Equal(nextSegs, c.segs) {
		c.segs = nextSegs
	}
	c.gen, c.text, c.raw = w.gen, t, raw
	return c.segs
}

// validDecorations drops decorations that lie outside t or split a
// character, and describes the first one dropped. Empty decorations are
// dropped silently.
func validDecorations(t string, ds []Decoration) (out []Decoration, bad string) {
	boundary := func(i int) bool { return i == len(t) || utf8.RuneStart(t[i]) }
	out = make([]Decoration, 0, len(ds))
	for _, d := range ds {
		switch {
		case d.start == d.end:
		case d.start < 0 || d.start > d.end || d.end > len(t):
			if bad == "" {
				bad = fmt.Sprintf("decoration [%d, %d) is out of range (text length %d)", d.start, d.end, len(t))
			}
		case !boundary(d.start) || !boundary(d.end):
			if bad == "" {
				bad = fmt.Sprintf("decoration [%d, %d) splits a character", d.start, d.end)
			}
		default:
			out = append(out, d)
		}
	}
	return out, bad
}

// decorationSegments resolves valid decorations, in any order and possibly
// overlapping, into sorted, non-overlapping segments: each property of a
// segment comes from the last decoration covering it that sets it.
func decorationSegments(ds []Decoration) []Decoration {
	// validDecorations already copied the input. Dense, ordered runs
	// with no overlap need neither events nor a second copy.
	for i := 1; i < len(ds); i++ {
		if ds[i].start < ds[i-1].end {
			out, _ := sweepDecorations(ds)
			return out
		}
	}
	return ds
}

type decorationEvent struct {
	at, index int
}

// A max-heap by provider order, independent of where a decoration starts.
// Entries point into the sorted event slice to avoid boxing each index.
type decorationHeap []*decorationEvent

func (h decorationHeap) Len() int           { return len(h) }
func (h decorationHeap) Less(i, j int) bool { return h[i].index > h[j].index }
func (h decorationHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *decorationHeap) Push(v any)        { *h = append(*h, v.(*decorationEvent)) }
func (h *decorationHeap) Pop() any {
	last := len(*h) - 1
	v := (*h)[last]
	*h = (*h)[:last]
	return v
}

// sweepDecorations counts property reads for complexity tests. Each
// decoration enters and leaves each heap at most once.
func sweepDecorations(ds []Decoration) (out []Decoration, reads int) {
	events := make([]decorationEvent, 0, 2*len(ds))
	for i, d := range ds {
		events = append(events, decorationEvent{d.start, i}, decorationEvent{d.end, i})
	}
	slices.SortFunc(events, func(a, b decorationEvent) int { return cmp.Compare(a.at, b.at) })

	// Expired entries buried under a later decoration can wait until they
	// reach the top. Only the winner contributes to the next segment.
	winner := func(h *decorationHeap, at int) Decoration {
		for len(*h) > 0 {
			reads++
			d := ds[(*h)[0].index]
			if d.end > at {
				return d
			}
			heap.Pop(h)
		}
		return Decoration{}
	}
	var colors, weights decorationHeap
	var start, active, italic, underline, strike int
	for i := range events {
		ev := &events[i]
		if start < ev.at && active > 0 {
			color := winner(&colors, start)
			out = append(out, Decoration{
				start: start, end: ev.at, color: color.color, hasColor: color.hasColor,
				weight: winner(&weights, start).weight,
				italic: italic > 0, underline: underline > 0, strike: strike > 0,
			})
		}
		start = ev.at
		reads++
		d := ds[ev.index]
		delta := -1
		if ev.at == d.start {
			delta = 1
			if d.hasColor {
				heap.Push(&colors, ev)
			}
			if d.weight != 0 {
				heap.Push(&weights, ev)
			}
		}
		active += delta
		if d.italic {
			italic += delta
		}
		if d.underline {
			underline += delta
		}
		if d.strike {
			strike += delta
		}
	}
	return out, reads
}

// editorRuns turns decoration segments of committed text into style runs
// of the shown text. With a composition, the shown text has preLen bytes in
// place of the committed bytes [a, c): segments before it keep their
// offsets, segments after it shift, and the composition itself is plain.
// styles[i] is the decoration of runs[i] (zero for plain text).
func editorRuns(segs []Decoration, a, c, preLen int) (runs []text.Run, styles []Decoration) {
	if len(segs) == 0 {
		return nil, nil
	}
	pos := 0
	add := func(s, e int, d Decoration) {
		if e <= s {
			return
		}
		if s > pos {
			runs = append(runs, text.Run{End: s})
			styles = append(styles, Decoration{})
		}
		runs = append(runs, text.Run{End: e, Weight: text.Weight(d.weight), Italic: d.italic})
		styles = append(styles, d)
		pos = e
	}
	shift := preLen - (c - a)
	for _, d := range segs {
		if a < 0 {
			add(d.start, d.end, d)
			continue
		}
		if d.start < a {
			add(d.start, min(d.end, a), d)
		}
		if d.end > c {
			add(max(d.start, c)+shift, d.end+shift, d)
		}
	}
	return runs, styles
}

// areaLayoutCache retains a multi-line field's incremental paragraph layout
// across frames (ADR-094 stage 1b). All caches live under elemState.area so
// Element, Style and node sizes stay unchanged and large documents bypass the
// global Paragraph LRU.
type areaLayoutCache struct {
	blocks  *text.Blocks
	rev     uint64
	st      text.Style
	opt     text.LayoutOptions
	fontGen uint64
	runs    []text.Run
	styles  []Decoration

	// Committed (non-preedit) decoration resolution.
	segsValid  bool
	segs       []Decoration
	plainRuns  []text.Run
	plainStyle []Decoration

	// Active preedit decoration resolution.
	preRunsValid bool
	preRunSegs   []Decoration
	preRunA      int
	preRunC      int
	preRunLen    int
	preRuns      []text.Run
	preStyles    []Decoration

	// O(1) checkpoint matching ed.text and ed.diff.rev for incremental updates.
	diffValid bool
	diffText  string
	diffRev   uint64

	// Committed row measurement cache so IME composition does not ping-pong
	// blocks back to the committed string inside editorRows.
	candidateRows bool // Adaptive measurement touched this cache since the last commit.
	rowsValid     bool
	rowsText      string
	rowsStyle     text.Style
	rowsOpt       text.LayoutOptions
	rowsFontGen   uint64
	rowsSegs      []Decoration
	rowsCount     int

	// Active IME composition tracked inside blocks.
	preActive       bool
	preText         string
	preCommitted    string
	preCommittedRev uint64
	preSelA         int
	preSelC         int
	preEnd          int
	preShown        string

	// Detached pre-edit layout for the committed paragraphs under [preSelA, preSelC),
	// so re-measuring committed editorRows across width changes during active
	// composition needs zero shaping and preserves c.blocks for preedit rendering.
	preSpan      *text.Blocks
	preSpanHead  int
	preSpanTail  int
	preSpanSegs  []Decoration
	preSpanValid bool
}

func sameStringStorage(a, b string) bool {
	return len(a) == len(b) && (len(a) == 0 || unsafe.StringData(a) == unsafe.StringData(b))
}

func sameDecoSlice(a, b []Decoration) bool {
	return len(a) == len(b) && (len(a) == 0 || unsafe.SliceData(a) == unsafe.SliceData(b))
}

func sameRunSlice(a, b []text.Run) bool {
	return len(a) == len(b) && (len(a) == 0 || unsafe.SliceData(a) == unsafe.SliceData(b))
}

func runsEqual(a, b []text.Run) bool {
	return sameRunSlice(a, b) || slices.Equal(a, b)
}

func decosEqual(a, b []Decoration) bool {
	return sameDecoSlice(a, b) || slices.Equal(a, b)
}

func validBlocksUpdateSpan(old, cur string, start, oldEnd, newEnd int) bool {
	return start >= 0 && start <= oldEnd && oldEnd <= len(old) &&
		start <= newEnd && newEnd <= len(cur) &&
		len(old)-oldEnd == len(cur)-newEnd
}

// mergeUpdateSpans composes two consecutive splices: first replacing [s1, oe1)
// with [s1, ne1), then replacing [s2, oe2) of that intermediate text with
// [s2, ne2), into the single equivalent splice from the original text.
func mergeUpdateSpans(s1, oe1, ne1, s2, oe2, ne2 int) (s, oe, ne int) {
	return min(s1, s2), oe1 + max(0, oe2-ne1), ne2 + max(0, ne1-oe2)
}

func (b *builder) areaTextOptions(n *node, maxW float32) (text.Style, text.LayoutOptions) {
	return areaTextOptionsWithScale(b.scale, b.effectiveTextScale(), n.ts, maxW)
}

func areaTextOptionsWithScale(scale, textScale float32, ts textStyle, maxW float32) (text.Style, text.LayoutOptions) {
	wrap := ts.overflowWrap
	if !ts.overflowWrapSet {
		wrap = OverflowWrapAnywhere
	}
	if scale > 0 {
		maxW = max(maxW, 1/scale)
	}
	st, opt := textOptionsWithScale(scale, textScale, textStyle{size: ts.size, weight: ts.weight, family: ts.family, lineHeight: ts.lineHeight, overflowWrap: wrap, layoutDirection: ts.layoutDirection, lang: ts.lang, fixedTextScale: ts.fixedTextScale}, maxW)
	opt.Wrap = true
	opt.MaxLines, opt.Ellipsis = 0, false
	return st, opt
}

// areaPlaceholderLayout lays out a short placeholder string without perturbing
// the main multi-line Blocks cache.
func (b *builder) areaPlaceholderLayout(n *node, maxW float32) *text.Paragraph {
	st, opt := b.areaTextOptions(n, maxW)
	return b.fonts.LayoutRuns(n.tf.placeholder, nil, st, opt)
}

func placeholderStartCaretX(p *text.Paragraph, shift func(*text.Line) float32) float32 {
	if len(p.Lines) > 0 {
		l := &p.Lines[0]
		return shift(l) + l.CaretXAffinity(0, text.AffinityStrong)
	}
	return shift(&text.Line{RightToLeft: p.EmptyRightToLeft})
}

func (b *builder) areaLayoutCache(n *node) *areaLayoutCache {
	if st := b.areaState(n); st != nil {
		if st.area == nil {
			b.w.areaIDs = append(b.w.areaIDs, n.id)
		}
		return st.areaCache()
	}
	return nil
}

// commitAreas drops multi-line layout caches whose element IDs were reused
// for non-multiline elements or whose states were released at commit.
func (w *windowRuntime) commitAreas(f *frame) {
	w.commitEditorCompletion(f)
	if len(w.areaIDs) == 0 {
		return
	}
	kept := w.areaIDs[:0]
	for _, id := range w.areaIDs {
		st := w.states[id]
		if st == nil || st.area == nil {
			continue
		}
		n := f.byID.get(id)
		if n == nil || n.kind != kindTextField || n.tf == nil || !n.tf.multiline {
			st.area = nil
			continue
		}
		st.area.candidateRows = false
		if st.area.rowsValid && (n.tf.maxRows <= max(1, n.tf.rows) || n.style.height.kind == lenPx || w.resolvedFieldText(n) == "") {
			st.area.rowsValid, st.area.rowsText, st.area.rowsSegs = false, "", nil
		}
		kept = append(kept, id)
	}
	clear(w.areaIDs[len(kept):])
	w.areaIDs = kept
}

// Track writes across the entire build attempt, including passes that
// measured an editor before it disappeared or became a fixed-row field.
func (w *windowRuntime) discardEditorMeasurements() {
	resetDeco := func(st *elemState) {
		if c := st.deco; c != nil && c.gen == w.gen {
			c.text, c.segs, c.raw = c.presentedText, c.presentedSegs, nil
			if !c.hasPresented {
				c.gen = 0
			}
		}
	}
	for _, id := range w.areaIDs {
		st := w.states[id]
		if st == nil || st.area == nil || !st.area.candidateRows {
			continue
		}
		*st.area = areaLayoutCache{}
		resetDeco(st)
	}
	for _, id := range w.decoIDs {
		if st := w.states[id]; st != nil && st.deco != nil && st.deco.gen == w.gen {
			st.deco.raw = nil
		}
	}
}

// commitDecos snapshots each decorated Editor's committed segments upon frame
// commit so a later failing frame cannot leak unpresented decorations into
// UnfocusedTextLines, and drops caches for elements leaving or stopping decorations.
func (w *windowRuntime) commitDecos(f *frame) {
	if len(w.decoIDs) == 0 {
		return
	}
	kept := w.decoIDs[:0]
	for _, id := range w.decoIDs {
		st := w.states[id]
		if st == nil || st.deco == nil {
			continue
		}
		n := f.byID.get(id)
		if n == nil || !isEditor(n) || n.tf.editor.decorations == nil {
			st.deco = nil
			continue
		}
		if st.deco.text == n.value {
			st.deco.presentedText = st.deco.text
			st.deco.presentedSegs = st.deco.segs
			st.deco.hasPresented = true
		} else {
			st.deco.hasPresented = false
			st.deco.presentedText = ""
			st.deco.presentedSegs = nil
		}
		st.deco.raw = nil
		kept = append(kept, id)
	}
	clear(w.decoIDs[len(kept):])
	w.decoIDs = kept
}

func (c *areaLayoutCache) resolveCommittedRuns(segs []Decoration) ([]text.Run, []Decoration) {
	if c != nil && c.segsValid && decosEqual(c.segs, segs) {
		c.segs = segs
		return c.plainRuns, c.plainStyle
	}
	runs, styles := editorRuns(segs, -1, -1, 0)
	if c != nil {
		c.segsValid = true
		c.segs = segs
		c.plainRuns = runs
		c.plainStyle = styles
	}
	return runs, styles
}

func (c *areaLayoutCache) resolvePreeditRuns(segs []Decoration, selA, selC, preLen int) ([]text.Run, []Decoration) {
	if c != nil && c.preRunsValid && c.preRunA == selA && c.preRunC == selC && c.preRunLen == preLen && decosEqual(c.preRunSegs, segs) {
		c.preRunSegs = segs
		return c.preRuns, c.preStyles
	}
	runs, styles := editorRuns(segs, selA, selC, preLen)
	if c != nil {
		c.preRunsValid = true
		c.preRunSegs = segs
		c.preRunA = selA
		c.preRunC = selC
		c.preRunLen = preLen
		c.preRuns = runs
		c.preStyles = styles
	}
	return runs, styles
}

func (c *areaLayoutCache) clearPreeditSpan() {
	c.preSpan = nil
	c.preSpanHead = 0
	c.preSpanTail = 0
	c.preSpanSegs = nil
	c.preSpanValid = false
}

func (c *areaLayoutCache) capturePreeditSpan(selA, selC int, segs []Decoration) {
	c.clearPreeditSpan()
	if c.blocks == nil {
		return
	}
	if span, head, tail, ok := c.blocks.ExtractEditSpan(selA, selC); ok {
		c.preSpan = span
		c.preSpanHead = head
		c.preSpanTail = tail
		c.preSpanSegs = segs
		c.preSpanValid = true
	}
}

func (c *areaLayoutCache) clearPreeditState() {
	c.preActive = false
	c.preText = ""
	c.preCommitted = ""
	c.preCommittedRev = 0
	c.preSelA = 0
	c.preSelC = 0
	c.preEnd = 0
	c.preShown = ""
	c.preRunsValid = false
	c.preRunSegs = nil
	c.preRuns = nil
	c.preStyles = nil
	c.clearPreeditSpan()
}

func (c *areaLayoutCache) syncDiffCheckpoint(ed *editState, text string) {
	if ed != nil && sameStringStorage(ed.text, text) {
		c.diffValid = true
		c.diffText = text
		c.diffRev = ed.diff.rev
		return
	}
	c.diffValid = false
	c.diffText = ""
	c.diffRev = 0
}

func (c *areaLayoutCache) resetBlocks(fs *text.FontSystem, fontGen uint64, s string, runs []text.Run, styles []Decoration, st text.Style, opt text.LayoutOptions) {
	if c.blocks == nil {
		c.blocks = fs.NewBlocks(s, runs, st, opt)
	} else {
		c.blocks.Reset(s, runs, st, opt)
	}
	c.fontGen = fontGen
	c.st = st
	c.opt = opt
	c.runs = runs
	c.styles = styles
	c.rev++
}

// ensureCommitted updates the cache to match committed text, segments, style
// and options without preedit composition.
func (c *areaLayoutCache) ensureCommitted(fs *text.FontSystem, fontGen uint64, ed *editState, committed string, runs []text.Run, styles []Decoration, st text.Style, opt text.LayoutOptions) {
	if c.blocks == nil || fontGen != c.fontGen || st != c.st {
		c.clearPreeditState()
		c.resetBlocks(fs, fontGen, committed, runs, styles, st, opt)
		c.syncDiffCheckpoint(ed, committed)
		return
	}
	changed := false
	if opt != c.opt {
		c.blocks.SetOptions(opt)
		c.opt = opt
		changed = true
	}
	oldText := c.blocks.Text()
	runsChanged := !runsEqual(c.runs, runs)
	if c.preActive {
		start, oldEnd, newEnd := 0, 0, 0
		usedFast := false
		if sameStringStorage(c.preCommitted, committed) && validBlocksUpdateSpan(oldText, committed, c.preSelA, c.preEnd, c.preSelC) {
			// Composition canceled without modifying committed text: re-lay out only the composition paragraph.
			start, oldEnd, newEnd = c.preSelA, c.preEnd, c.preSelC
			usedFast = true
		} else if ed != nil && sameStringStorage(ed.text, committed) && ed.diff.rev > c.preCommittedRev {
			if ds, doe, dne, ok := ed.diff.combinedSince(c.preCommittedRev); ok {
				s, oe, ne := mergeUpdateSpans(c.preSelA, c.preEnd, c.preSelC, ds, doe, dne)
				if validBlocksUpdateSpan(oldText, committed, s, oe, ne) {
					start, oldEnd, newEnd = s, oe, ne
					usedFast = true
				}
			}
		}
		if !usedFast {
			if oldText == committed {
				start, oldEnd, newEnd = 0, 0, 0
			} else {
				start, oldEnd, newEnd = changedRange(oldText, committed)
			}
		}
		c.blocks.Update(committed, runs, start, oldEnd, newEnd)
		if runsChanged {
			c.runs = runs
		}
		c.styles = styles
		c.clearPreeditState()
		c.syncDiffCheckpoint(ed, committed)
		c.rev++
		return
	}

	if sameStringStorage(oldText, committed) {
		if runsChanged {
			c.blocks.Update(committed, runs, 0, 0, 0)
			c.runs = runs
			changed = true
		}
		c.styles = styles
		c.syncDiffCheckpoint(ed, committed)
		if changed {
			c.rev++
		}
		return
	}

	start, oldEnd, newEnd := 0, 0, 0
	usedFast := false
	if ed != nil && sameStringStorage(ed.text, committed) && c.diffValid && sameStringStorage(c.diffText, oldText) {
		if ds, doe, dne, ok := ed.diff.combinedSince(c.diffRev); ok && validBlocksUpdateSpan(oldText, committed, ds, doe, dne) {
			start, oldEnd, newEnd = ds, doe, dne
			usedFast = true
		}
	}
	if !usedFast {
		if oldText == committed {
			// Equal content in a distinct Go string header: only relink s and
			// update runs without reshaping unchanged paragraphs (unless empty).
			if oldText != "" || runsChanged {
				c.blocks.Update(committed, runs, 0, 0, 0)
				if runsChanged {
					c.runs = runs
				}
				changed = true
			}
			c.styles = styles
			c.syncDiffCheckpoint(ed, committed)
			if changed {
				c.rev++
			}
			return
		}
		start, oldEnd, newEnd = changedRange(oldText, committed)
	}
	c.blocks.Update(committed, runs, start, oldEnd, newEnd)
	if runsChanged {
		c.runs = runs
	}
	c.styles = styles
	c.syncDiffCheckpoint(ed, committed)
	c.rev++
}

// ensurePreedit updates the cache to display active IME composition pre inside
// committed without invalidating unaffected paragraphs.
func (c *areaLayoutCache) ensurePreedit(fs *text.FontSystem, fontGen uint64, ed *editState, committed string, segs []Decoration, pre string, preCaret int, st text.Style, opt text.LayoutOptions) (shown string, preStart, caret int, runs []text.Run, styles []Decoration) {
	selA, selC := ed.selRange()
	runs, styles = c.resolvePreeditRuns(segs, selA, selC, len(pre))
	if c != nil && c.preActive && c.preText == pre && sameStringStorage(c.preCommitted, committed) && c.preSelA == selA && c.preSelC == selC {
		shown = c.preShown
		preStart, caret = selA, selA+preCaret
	} else {
		shown, preStart, caret = withPreedit(ed, pre, preCaret)
	}
	if c == nil {
		return shown, preStart, caret, runs, styles
	}
	if c.blocks != nil && fontGen == c.fontGen && st == c.st &&
		c.preActive && sameStringStorage(c.preCommitted, committed) && c.preSelA == selA && c.preSelC == selC {
		changed := false
		if opt != c.opt {
			c.blocks.SetOptions(opt)
			c.opt = opt
			changed = true
		}
		runsChanged := !runsEqual(c.runs, runs)
		if pre == c.preText {
			if runsChanged {
				c.blocks.Update(shown, runs, 0, 0, 0)
				c.runs = runs
				changed = true
				if c.preSpanValid && !decosEqual(c.preSpanSegs, segs) {
					c.clearPreeditSpan()
				}
			}
			c.styles = styles
			if changed {
				c.rev++
			}
			return shown, preStart, caret, runs, styles
		}
		if validBlocksUpdateSpan(c.blocks.Text(), shown, selA, c.preEnd, selA+len(pre)) {
			c.blocks.Update(shown, runs, selA, c.preEnd, selA+len(pre))
			if runsChanged {
				c.runs = runs
			}
			if c.preSpanValid && !decosEqual(c.preSpanSegs, segs) {
				c.clearPreeditSpan()
			}
			c.styles = styles
			c.preText = pre
			c.preEnd = selA + len(pre)
			c.preShown = shown
			c.rev++
			return shown, preStart, caret, runs, styles
		}
	}
	// Entering composition from committed text (or after committed, font, style,
	// or selection changed): align blocks to committed first so untouched prefix
	// and suffix paragraphs can be preserved for zero-reshape width changes.
	cRuns, cStyles := c.resolveCommittedRuns(segs)
	c.ensureCommitted(fs, fontGen, ed, committed, cRuns, cStyles, st, opt)
	if validBlocksUpdateSpan(c.blocks.Text(), shown, selA, selC, selA+len(pre)) {
		if sameStringStorage(c.blocks.Text(), committed) {
			c.capturePreeditSpan(selA, selC, segs)
		} else {
			c.clearPreeditSpan()
		}
		c.blocks.Update(shown, runs, selA, selC, selA+len(pre))
	} else {
		c.clearPreeditSpan()
		start, oldEnd, newEnd := changedRange(c.blocks.Text(), shown)
		c.blocks.Update(shown, runs, start, oldEnd, newEnd)
	}
	if !runsEqual(c.runs, runs) {
		c.runs = runs
	}
	c.styles = styles
	c.preActive = true
	c.preText = pre
	c.preCommitted = committed
	c.preCommittedRev = ed.diff.rev
	c.preSelA = selA
	c.preSelC = selC
	c.preEnd = selA + len(pre)
	c.preShown = shown
	c.diffValid = false
	c.diffText = ""
	c.rev++
	return shown, preStart, caret, runs, styles
}

// areaBlocks ensures n's multi-line Blocks cache matches committed text value
// and its decorations segs at logical width maxW. Returns the Blocks,
// resolved decoration styles aligned with glyph runs, and the layout revision.
func (b *builder) areaBlocks(n *node, ed *editState, value string, segs []Decoration, maxW float32) (blk *text.Blocks, styles []Decoration, rev uint64) {
	st, opt := b.areaTextOptions(n, maxW)
	fontGen := b.fonts.Generation()
	c := b.areaLayoutCache(n)
	runs, decos := c.resolveCommittedRuns(segs)
	if c == nil {
		return b.fonts.NewBlocks(value, runs, st, opt), decos, 0
	}
	c.ensureCommitted(b.fonts, fontGen, ed, value, runs, decos, st, opt)
	return c.blocks, c.styles, c.rev
}

// areaPreeditBlocks updates n's multi-line Blocks cache to show composition
// pre in place of ed's selection inside committed text value.
func (b *builder) areaPreeditBlocks(n *node, ed *editState, committed string, segs []Decoration, pre string, preCaret int, maxW float32) (shown string, preStart, caret int, blk *text.Blocks, styles []Decoration, rev uint64) {
	st, opt := b.areaTextOptions(n, maxW)
	fontGen := b.fonts.Generation()
	c := b.areaLayoutCache(n)
	shown, preStart, caret, runs, decos := c.ensurePreedit(b.fonts, fontGen, ed, committed, segs, pre, preCaret, st, opt)
	if c == nil {
		return shown, preStart, caret, b.fonts.NewBlocks(shown, runs, st, opt), decos, 0
	}
	return shown, preStart, caret, c.blocks, c.styles, c.rev
}

func (c *areaLayoutCache) preeditCommittedRows() (int, bool) {
	if c == nil || !c.preActive || !c.preSpanValid || c.blocks == nil {
		return 0, false
	}
	total := c.blocks.Paragraphs()
	if c.preSpanHead < 0 || c.preSpanTail < 0 || c.preSpanHead+c.preSpanTail > total {
		return 0, false
	}
	middle := 0
	for i := c.preSpanHead; i < total-c.preSpanTail; i++ {
		p, _, _ := c.blocks.Paragraph(i)
		middle += len(p.Lines)
	}
	rows := c.blocks.LineCount() - middle
	if c.preSpan != nil {
		rows += c.preSpan.LineCount()
	}
	var trailing bool
	switch {
	case c.preSpanTail > 0:
		trailing = blocksTrailingLine(c.blocks)
	case c.preSpan != nil:
		trailing = blocksTrailingLine(c.preSpan)
	case c.preSpanHead > 0:
		p, start, _ := c.blocks.Paragraph(c.preSpanHead - 1)
		end := len(c.blocks.Text())
		if c.preSpanHead < total {
			_, end, _ = c.blocks.Paragraph(c.preSpanHead)
		}
		trailing = len(p.Lines) > 0 && p.Lines[len(p.Lines)-1].End+start < end
	}
	if trailing {
		rows++
	}
	return rows, true
}

// editorRowMeasurement holds the committed inputs for one leaf. The cache
// and edit checkpoint accelerate shaping without retaining the frame.
type editorRowMeasurement struct {
	value        string
	maxRows      int
	decorations  func(string) []Decoration
	runs         *[]text.Run
	segs, styles []Decoration
	cache        *areaLayoutCache
	edit         *editState
}

func (ed *editorRowMeasurement) resolve() {
	if ed.runs != nil {
		return
	}
	if ed.cache != nil {
		ed.cache.candidateRows = true
	}
	if ed.decorations != nil {
		ed.segs = ed.decorations(ed.value)
		ed.decorations = nil
	}
	runs, styles := ed.cache.resolveCommittedRuns(ed.segs)
	ed.runs, ed.styles = &runs, styles
}

// areaEditorRows measures wrapped committed text, excluding any composition.
func (l *fieldLeaf) areaEditorRows(maxW float32) int {
	st, opt := areaTextOptionsWithScale(l.scale, l.textScale, l.ts, maxW)
	fontGen := l.fonts.Generation()
	ed := l.editor
	ed.resolve()
	value, segs, c := ed.value, ed.segs, ed.cache
	if c != nil && c.rowsValid && c.fontGen == fontGen && c.rowsFontGen == fontGen &&
		c.rowsStyle == st && c.rowsOpt == opt && decosEqual(c.rowsSegs, segs) &&
		(sameStringStorage(c.rowsText, value) || c.rowsText == value) {
		c.rowsText = value
		c.rowsSegs = segs
		return c.rowsCount
	}
	if c != nil && c.preActive && c.preSpanValid && c.fontGen == fontGen && c.st == st &&
		sameStringStorage(c.preCommitted, value) && decosEqual(c.preSpanSegs, segs) {
		if c.opt != opt {
			c.blocks.SetOptions(opt)
			c.opt = opt
			c.rev++
		}
		if c.preSpan != nil {
			c.preSpan.SetOptions(opt)
		}
		if rows, ok := c.preeditCommittedRows(); ok {
			c.rowsValid = true
			c.rowsText = value
			c.rowsStyle = st
			c.rowsOpt = opt
			c.rowsFontGen = fontGen
			c.rowsSegs = segs
			c.rowsCount = rows
			return rows
		}
	}
	var blk *text.Blocks
	if c == nil {
		blk = l.fonts.NewBlocks(value, *ed.runs, st, opt)
	} else {
		c.ensureCommitted(l.fonts, fontGen, ed.edit, value, *ed.runs, ed.styles, st, opt)
		blk = c.blocks
	}
	rows := blocksRows(blk)
	if c != nil {
		c.rowsValid = true
		c.rowsText = value
		c.rowsStyle = st
		c.rowsOpt = opt
		c.rowsFontGen = fontGen
		c.rowsSegs = segs
		c.rowsCount = rows
	}
	return rows
}

// addDecoratedGlyphs paints a line of decorated text: each run in its
// decoration's color (base when it sets none), underlined or struck
// through as it asks (k scales the line as in addGlyphs).
func (b *builder) addDecoratedGlyphs(sc *scene.Scene, line *text.Line, x, baseline, size, k float32, styles []Decoration, base scene.Color, opacity float32) {
	for i := 0; i < len(line.Glyphs); {
		r := line.Glyphs[i].Run
		j := i
		for j < len(line.Glyphs) && line.Glyphs[j].Run == r {
			j++
		}
		var d Decoration
		if r < len(styles) {
			d = styles[r]
		}
		col := base
		if d.hasColor {
			col = toSceneColor(d.color, opacity)
		}
		part := *line
		part.Glyphs = line.Glyphs[i:j]
		b.addGlyphs(sc, &part, x, baseline, size, k, col)
		if !greeked(sc, k*size) {
			addTextLines(sc, part.Glyphs, x, baseline, k, d.underline, d.strike, col)
		}
		i = j
	}
}
