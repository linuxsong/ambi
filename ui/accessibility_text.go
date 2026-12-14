package ui

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// The key tracks the actual inputs to text layout and placement. Selection
// only affects layout when an IME composition replaces the selected bytes.
type fieldTextLayout struct {
	value, preedit, placeholder                string
	replaceStart, replaceEnd                   int
	paragraph                                  *text.Paragraph
	blocks                                     *text.Blocks
	blocksRev                                  uint64
	firstLineID                                *uint64
	fonts                                      *text.FontSystem
	style                                      text.Style
	options                                    text.LayoutOptions
	content, clip                              Rect
	scale, zoom, scrollX, scrollY, layoutWidth float32
	secure, multiline                          bool
}

func (k *fieldTextLayout) compositionLines() lineSplice {
	return structuralEdit(k.value, k.replaceStart, k.replaceEnd, k.preedit, true)
}

type fieldTextCache struct {
	key         fieldTextLayout
	decorations []Decoration
	snapshot    platform.AccessibleText
	lines       *fieldTextLines
}

// TextLines implements platform.TextLinesHandler.
func (h *platformHandler) TextLines(id string) (platform.AccessibleText, bool) {
	w := h.rt()
	n, ed := w.imeField()
	if ed == nil || id != "" && id != n.id {
		return platform.AccessibleText{}, false
	}
	pre, pc := w.preeditIn(n)
	st, opt := textOptionsWithScale(w.scale, w.presentedTextScale(), n.ts, 0)
	// The lines are in the field's space, as its AXNode bounds (ADR-096).
	key := fieldTextLayout{
		value: ed.text, preedit: pre, placeholder: n.tf.placeholder,
		fonts: w.app.fonts, style: st, options: opt, content: n.contentBox(),
		clip: n.paddingBox().Intersect(w.presented.visible(n)), scale: w.scale, zoom: n.zoom,
		layoutWidth: n.layoutContent(w.scale).Width * w.scale,
		scrollX:     ed.scrollX, scrollY: n.scroll.Y * w.scale, secure: n.tf.secure, multiline: n.tf.multiline,
	}
	if key.multiline {
		if ed.lines == nil {
			ed.lines = &editLines{}
			ed.lines.reset(ed.text)
		}
		key.firstLineID = &ed.lines.ids[0]
	}
	if pre != "" {
		key.replaceStart, key.replaceEnd = ed.selRange()
	}
	var decorations []Decoration
	var preDoc string
	var hasPreDoc bool
	if key.multiline {
		th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
		b := &builder{w: w, th: th, fonts: w.app.fonts, scale: w.scale, textScale: w.presentedTextScale()}
		segs := w.editorDecorations(n, ed.text)
		decorations = segs
		width := n.layoutContent(w.scale).Width
		if pre != "" {
			preDoc, _, _, key.blocks, _, key.blocksRev = b.areaPreeditBlocks(n, ed, ed.text, segs, pre, pc, width)
			hasPreDoc = true
		} else {
			key.blocks, _, key.blocksRev = b.areaBlocks(n, ed, ed.text, segs, width)
		}
	} else {
		key.paragraph = n.para
		if isEditor(n) && n.tf.editor.decorations != nil && (pre != "" || n.para == nil || n.value != ed.text) {
			// A decoration may change on a frame without the committed text
			// changing. An available presented paragraph already captures it.
			decorations = w.editorDecorations(n, ed.text)
		}
	}
	cache := w.accessibleText
	if cache == nil || cache.key != key || !slices.Equal(cache.decorations, decorations) {
		var doc platform.TextState
		if hasPreDoc {
			caret := key.replaceStart + pc
			doc = platform.TextState{Text: preDoc, SelStart: caret, SelEnd: caret, MarkStart: key.replaceStart, MarkEnd: key.replaceStart + len(pre)}
		} else {
			doc = w.imeDoc(n, ed)
		}
		lines := &fieldTextLines{value: doc.Text, multiline: key.multiline, secure: key.secure,
			blocks: key.blocks, content: key.content, clip: key.clip, scale: w.scale / n.zoom,
			layoutWidth: key.layoutWidth, scrollX: ed.scrollX, scrollY: key.scrollY}
		if key.multiline {
			lines.hardIDs = ed.lines.ids
			if pre != "" {
				change := key.compositionLines()
				// Input methods replace their entire marked string on each update.
				// If its hard-line structure is unchanged, retain its provisional IDs.
				if cache != nil && cache.key.preedit != "" && cache.key.firstLineID == key.firstLineID &&
					cache.key.value == key.value && cache.key.replaceStart == key.replaceStart && cache.key.replaceEnd == key.replaceEnd &&
					(cache.key.preedit == pre || cache.key.compositionLines() == change) {
					lines.hardIDs = cache.lines.hardIDs
				} else {
					lines.hardIDs = ed.lines.apply(lines.hardIDs, change)
				}
			}
		} else {
			line, _, x, y, height := w.imeFieldLine(n, ed, doc)
			lines.single = line
			lines.singleBox = Rect{X: x, Y: y, Height: height}
			if line != nil && doc.Text != "" {
				lines.singleBox.Width = line.Width / lines.scale
			}
		}
		var previous *fieldTextLines
		if cache != nil && cache.key.secure == key.secure && cache.key.multiline == key.multiline {
			previous = cache.lines
		}
		lines.prepare(previous)
		snapshot := platform.AccessibleText{ID: n.id, Text: doc.Text,
			Source: &platform.TextLineSource{Count: lines.count(), At: lines.line}}
		cache = &fieldTextCache{key: key, decorations: decorations, lines: lines, snapshot: snapshot}
		w.accessibleText = cache
	}
	out := cache.snapshot
	out.Anchor, out.Caret = ed.anchor, ed.caret
	if pre != "" {
		out.Anchor = key.replaceStart + pc
		out.Caret = out.Anchor
	}
	out.Selecting = w.selectingCharacters(n.id)
	return out, true
}

type unfocusedTextLayout struct {
	paragraph   *text.Paragraph
	runs        []text.Run
	fontGen     uint64
	style       text.Style
	opt         text.LayoutOptions
	rightToLeft bool
	multiline   bool
}

func (a unfocusedTextLayout) equal(b unfocusedTextLayout) bool {
	return a.paragraph == b.paragraph &&
		a.fontGen == b.fontGen &&
		a.style == b.style &&
		a.opt == b.opt &&
		a.rightToLeft == b.rightToLeft &&
		a.multiline == b.multiline &&
		runsEqual(a.runs, b.runs)
}

// UnfocusedTextLines implements platform.UnfocusedTextLinesHandler.
func (h *platformHandler) UnfocusedTextLines(id string, previous platform.UnfocusedText) (platform.UnfocusedText, bool) {
	w := h.rt()
	if id == "" || w.closed || w.presented == nil || w.presented.ax == nil {
		return platform.UnfocusedText{}, false
	}
	n := w.presented.byID.get(id)
	if n == nil || n.kind != kindTextField || n.isHidden() || w.presented.blocked(n) {
		return platform.UnfocusedText{}, false
	}
	var out platform.UnfocusedText
	value := n.value // only the committed frame, with no preedit or live binding reads
	if n.tf.secure {
		out.MaskedLength = len(text.GraphemeBoundaries(value)) - 1
		return out, true
	}
	var areaBlocks *text.Blocks
	var fontGen uint64
	var wantSt text.Style
	var wantOpt text.LayoutOptions
	var wantRuns []text.Run
	rtl := n.ts.layoutDirection == LayoutDirectionRightToLeft
	if n.tf.multiline {
		scale := w.presented.scale
		if scale <= 0 {
			scale = w.scale
		}
		th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
		b := &builder{w: w, th: th, fonts: w.app.fonts, scale: scale, textScale: w.presentedTextScale()}
		fontGen = w.presented.fontGen
		if fontGen == 0 && w.app.fonts != nil {
			fontGen = w.app.fonts.Generation()
		}
		wantSt, wantOpt = b.areaTextOptions(n, n.layoutContent(scale).Width)
		if isEditor(n) && n.tf.editor.decorations != nil && value != "" {
			segs := w.editorDecorations(n, value)
			if st := w.states[id]; st != nil && st.area != nil && st.area.segsValid && decosEqual(st.area.segs, segs) {
				wantRuns = st.area.plainRuns
			} else {
				wantRuns, _ = editorRuns(segs, -1, -1, 0)
			}
		}
	}
	key := unfocusedTextLayout{
		paragraph:   n.para,
		runs:        wantRuns,
		fontGen:     fontGen,
		style:       wantSt,
		opt:         wantOpt,
		rightToLeft: rtl,
		multiline:   n.tf.multiline,
	}
	if old, ok := previous.Layout.(unfocusedTextLayout); ok && old.equal(key) && previous.Text == value {
		return previous, true
	}
	if n.tf.multiline && value != "" {
		if st := w.states[id]; st != nil && st.area != nil && st.area.blocks != nil &&
			!st.area.preActive && sameStringStorage(st.area.blocks.Text(), value) &&
			st.area.fontGen == fontGen && st.area.st == wantSt && st.area.opt == wantOpt &&
			runsEqual(st.area.runs, wantRuns) {
			areaBlocks = st.area.blocks
		} else if w.app.fonts != nil {
			// A failed frame mutated or invalidated st.area, or the area has not
			// painted yet; lay out the presented node without mutating st.area.
			areaBlocks = w.app.fonts.NewBlocks(value, wantRuns, wantSt, wantOpt)
		}
	}
	var layout []text.Line
	lineCap := 1
	if value != "" && areaBlocks != nil {
		lineCap = areaBlocks.LineCount()
	} else if value != "" && key.paragraph != nil {
		layout = key.paragraph.Lines
		if len(layout) != 0 && layout[len(layout)-1].Start > len(value) {
			layout = nil
		}
		lineCap = max(1, len(layout))
	}
	lines := make([]platform.TextLine, 0, lineCap)
	wordCursor := text.NewWordCursor(value)
	appendLine := func(start, end int, rtl bool) {
		data := segmentLine(lexicalLine{value[start:end], wordCursor.StateAt(start)}, false)
		var id uint64
		if !key.multiline {
			id = 1 // the focused single-line representation uses the same key
		}
		lines = append(lines, platform.TextLine{ID: id, Start: start, End: end, RightToLeft: rtl,
			Clusters: data.clusters, WordStarts: data.words})
	}
	if value != "" && areaBlocks != nil {
		var prevStart int
		var prevRTL, hasPrev bool
		for bl := range areaBlocks.LinesFrom(0, 0) {
			curStart := bl.Start + bl.Line.Start
			if hasPrev {
				appendLine(prevStart, curStart, prevRTL)
			}
			prevStart, prevRTL, hasPrev = curStart, bl.Line.RightToLeft, true
		}
		if hasPrev {
			appendLine(prevStart, len(value), prevRTL)
		} else {
			appendLine(0, len(value), w.app.fonts.RightToLeft(value, key.rightToLeft))
		}
	} else if len(layout) != 0 {
		for i, line := range layout {
			end := len(value)
			if i+1 < len(layout) {
				end = layout[i+1].Start
			}
			appendLine(line.Start, end, line.RightToLeft)
		}
	} else {
		start := 0
		if key.multiline {
			for offset, r := range value {
				if !text.IsLineBreak(r) || r == '\r' && offset+1 < len(value) && value[offset+1] == '\n' {
					continue
				}
				end := offset + utf8.RuneLen(r)
				appendLine(start, end, w.app.fonts.RightToLeft(value[start:end], key.rightToLeft))
				start = end
			}
		}
		appendLine(start, len(value), w.app.fonts.RightToLeft(value[start:], key.rightToLeft))
	}
	out.Text, out.Layout = value, key
	out.Source = &platform.TextLineSource{Count: len(lines), At: func(i int) platform.TextLine { return lines[i] }}
	return out, true
}

// The layout owns the absolute byte offsets and line boxes. Only the small
// visible portion needs per-grapheme coordinates. Lexical slices are relative
// to their line, so an insertion before it never invalidates them.
type accessLine struct {
	entry     text.WordState
	line      *text.Line
	paraStart int
	start     int
	end       int
	top       float32
}

type fieldTextLines struct {
	value                                string
	multiline, secure                    bool
	blocks                               *text.Blocks
	single                               *text.Line
	singleBox, content, clip             Rect
	scale, layoutWidth, scrollX, scrollY float32

	hardIDs []uint64
	wraps   []wrappedHardLine // sorted visual ranges of hard lines that wrapped
	lines   []accessLine

	words   map[lexicalLine]*lineSegmentation
	visible map[int]platform.TextLine
}

type wrappedHardLine struct{ first, last, hard int }

// identity translates a visual index to a hard line and its wrap ordinal.
// Unwrapped documents use the immutable hard ID slice directly.
func (l *fieldTextLines) identity(index int) (uint64, int) {
	if !l.multiline {
		return 1, 0
	}
	hard, wrap := index, 0
	if len(l.wraps) > 0 {
		next, _ := slices.BinarySearchFunc(l.wraps, index, func(w wrappedHardLine, index int) int { return w.last - index })
		switch {
		case next < len(l.wraps) && index >= l.wraps[next].first:
			line := l.wraps[next]
			hard, wrap = line.hard, index-line.first
		case next > 0:
			line := l.wraps[next-1]
			hard -= line.last - line.hard
		}
	}
	if hard < 0 || hard >= len(l.hardIDs) {
		return 0, 0
	}
	return l.hardIDs[hard], wrap
}

type lexicalLine struct {
	value string
	entry text.WordState
}

type lineSegmentation struct {
	clusters, words []int
	current         bool
}

func (l *fieldTextLines) count() int {
	if l.multiline {
		if len(l.lines) > 0 || l.blocks == nil {
			return len(l.lines)
		}
		return l.blocks.LineCount()
	}
	return 1
}

func (l *fieldTextLines) layout(i int) (line *text.Line, paraStart, start, end int, top float32) {
	if !l.multiline {
		return l.single, 0, 0, len(l.value), l.singleBox.Y
	}
	al := &l.lines[i]
	return al.line, al.paraStart, al.start, al.end, al.top
}

func (l *fieldTextLines) lexical(start, end int) lexicalLine {
	return lexicalLine{l.value[start:end], text.WordPrefixState(l.value, start)}
}

func (l *fieldTextLines) box(line *text.Line, top float32) Rect {
	if !l.multiline {
		return l.singleBox
	}
	x := l.content.X + (startShift(l.layoutWidth)(line)-l.scrollX)/l.scale
	return Rect{X: x, Y: l.content.Y + (top-l.scrollY)/l.scale,
		Width: line.Width / l.scale, Height: line.Height / l.scale}
}

// prepare refreshes the lexical memo to contain exactly the current document's
// distinct visual lines. The memo is shared on the UI thread; older snapshots
// can recompute evicted entries from their own immutable text and layout.
// Published slices and old snapshots' visible geometry are never overwritten.
func (l *fieldTextLines) prepare(previous *fieldTextLines) {
	if previous != nil && (!l.secure || previous.value == l.value) {
		l.words = previous.words
	}
	if l.words == nil {
		l.words = make(map[lexicalLine]*lineSegmentation)
	}
	count := 1
	if l.multiline && l.blocks != nil {
		count = l.blocks.LineCount()
		l.lines = make([]accessLine, count)
		i := 0
		for bl := range l.blocks.LinesFrom(0, 0) {
			curStart := bl.Start + bl.Line.Start
			if i > 0 {
				l.lines[i-1].end = curStart
			}
			l.lines[i] = accessLine{
				line:      bl.Line,
				paraStart: bl.Start,
				start:     curStart,
				top:       bl.Top,
			}
			i++
		}
		if i > 0 {
			l.lines[i-1].end = len(l.value)
		}
		l.lines = l.lines[:i]
		count = i
	} else {
		l.lines = make([]accessLine, 1)
		l.lines[0] = accessLine{
			line:  l.single,
			start: 0,
			end:   len(l.value),
			top:   l.singleBox.Y,
		}
	}
	wordCursor := text.NewWordCursor(l.value)
	var hard, first, previousEnd int
	for i := 0; i < count; i++ {
		layout, paraStart, start, end, top := l.layout(i)
		if i > 0 {
			if start > previousEnd {
				hard++
				first = i
			} else if first == i-1 {
				l.wraps = append(l.wraps, wrappedHardLine{first, i, hard})
			} else {
				l.wraps[len(l.wraps)-1].last = i
			}
		}
		if layout != nil {
			previousEnd = paraStart + layout.End
		}
		var entry text.WordState
		if !l.secure {
			entry = wordCursor.StateAt(start)
		}
		l.lines[i].entry = entry
		key := lexicalLine{l.value[start:end], entry}
		data := l.words[key]
		if data == nil {
			data = segmentLine(key, l.secure)
			// A substring used as a long-lived key would pin a whole older
			// editor document when the other lines changed.
			key.value = strings.Clone(key.value)
			l.words[key] = data
		}
		data.current = true
		box := l.box(layout, top)
		visible := box
		visible.Width = max(1, visible.Width)
		if layout == nil || start == end || visible.Intersect(l.clip).Empty() {
			continue
		}
		line := platform.TextLine{X: box.X}
		if previous != nil {
			// Insertions or deletions may have moved an unchanged suffix.
			for _, oldIndex := range [2]int{i, i + previous.count() - count} {
				if old, ok := previous.visible[oldIndex]; ok && previous.scale == l.scale && old.X == line.X {
					oldLayout, _, a, b, _ := previous.layout(oldIndex)
					if previous.value[a:b] == l.value[start:end] && sameGlyphLayout(layout, oldLayout) {
						line.ClusterX, line.ClusterWidth = old.ClusterX, old.ClusterWidth
						break
					}
				}
			}
		}
		if line.ClusterX == nil {
			offsets := make([]int, len(data.clusters)+1)
			offsets[0] = start
			if !l.secure {
				offsets[0] -= paraStart
			}
			for j, length := range data.clusters {
				offsets[j+1] = offsets[j] + length
			}
			addTextLineBoxes(&line, layout, offsets, l.value, l.secure, l.scale)
		}
		if l.visible == nil {
			l.visible = make(map[int]platform.TextLine)
		}
		l.visible[i] = line
	}
	for key, data := range l.words {
		if !data.current {
			delete(l.words, key)
		} else {
			data.current = false
		}
	}
}

func sameGlyphLayout(a, b *text.Line) bool {
	if a == b {
		return true
	}
	if a.RightToLeft != b.RightToLeft || a.End-a.Start != b.End-b.Start ||
		a.Width != b.Width || len(a.Glyphs) != len(b.Glyphs) {
		return false
	}
	for i, g := range a.Glyphs {
		h := b.Glyphs[i]
		g.Cluster -= a.Start
		h.Cluster -= b.Start
		if g != h {
			return false
		}
	}
	return true
}

func segmentLine(key lexicalLine, secure bool) *lineSegmentation {
	bounds := text.GraphemeBoundaries(key.value)
	data := &lineSegmentation{clusters: make([]int, len(bounds)-1)}
	for i := range data.clusters {
		data.clusters[i] = bounds[i+1] - bounds[i]
	}
	if secure {
		if len(data.clusters) > 0 {
			data.words = []int{0}
		}
		return data
	}
	data.words = text.AppendWordStarts(key.value, key.entry, bounds, nil)
	return data
}

func (l *fieldTextLines) line(i int) platform.TextLine {
	layout, _, start, end, top := l.layout(i)
	var key lexicalLine
	if i >= 0 && i < len(l.lines) {
		key = lexicalLine{l.value[start:end], l.lines[i].entry}
	} else {
		key = l.lexical(start, end)
	}
	data := l.words[key]
	if data == nil {
		data = segmentLine(key, l.secure)
	}
	box := l.box(layout, top)
	visible := l.visible[i]
	id, wrap := l.identity(i)
	return platform.TextLine{ID: id, WrapIndex: wrap, Start: start, End: end, X: box.X, Y: box.Y, Width: box.Width, Height: box.Height,
		RightToLeft: layout != nil && layout.RightToLeft, Clusters: data.clusters, WordStarts: data.words,
		ClusterX: visible.ClusterX, ClusterWidth: visible.ClusterWidth}
}

func addTextLineBoxes(line *platform.TextLine, layout *text.Line, offsets []int, value string, secure bool, scale float32) {
	if secure {
		// The drawing uses a bullet per rune. One accessibility grapheme
		// may occupy several of those bullets.
		shown := make([]int, len(offsets))
		for i := 1; i < len(offsets); i++ {
			shown[i] = shown[i-1] + utf8.RuneCountInString(value[offsets[i-1]:offsets[i]])*len(bullet)
		}
		offsets = shown
	}
	count := len(offsets) - 1
	line.ClusterX = make([]float32, count)
	line.ClusterWidth = make([]float32, count)
	i := 0
	for box := range layout.RangeBoxes(offsets) {
		line.ClusterX[i] = line.X + box.Left/scale
		line.ClusterWidth[i] = (box.Right - box.Left) / scale
		i++
	}
}

// AXTextTarget implements platform.AXTextTargetHandler.
func (h *platformHandler) AXTextTarget(id string) bool {
	w := h.rt()
	if w.closed || w.isModalBlocked() {
		return false
	}
	n := w.focusedNode()
	return n != nil && n.id == id && n.kind == kindTextField && !n.disabled &&
		!n.tf.readOnly && !w.composing && w.presented.sem.Find(id) != nil
}
