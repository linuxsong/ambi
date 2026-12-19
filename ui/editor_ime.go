package ui

import (
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// The input method of a self-drawn field reads the field between frames
// through these queries; edits since the last frame are already in the
// field's state.

// An external edit or a read-only transition ends only this field's
// composition. The normal text-input sync publishes the new revision.
func (w *windowRuntime) discardFieldPreedit(n *node) {
	if w.focus == n.id && (w.composing || w.imeCommitPending) {
		w.clearComposition()
	}
}

// imeField returns the focused self-drawn field and its state.
func (w *windowRuntime) imeField() (*node, *editState) {
	if w.isClosingOrClosed() || w.isModalBlocked() {
		return nil, nil
	}
	n := w.focusedNode()
	if n == nil || n.kind != kindTextField || n.disabled {
		return nil, nil
	}
	ed := w.fieldEdit(n)
	if ed == nil {
		return nil, nil
	}
	return n, ed
}

// imeDoc returns the field's document as the input method sees it: the
// committed text with the composition in place of the selection.
func (w *windowRuntime) imeDoc(n *node, ed *editState) platform.TextState {
	if pre, pc := w.preeditIn(n); pre != "" && !n.tf.readOnly {
		doc, start, caret := withPreedit(ed, pre, pc)
		return platform.TextState{Text: doc, SelStart: caret, SelEnd: caret,
			MarkStart: start, MarkEnd: start + len(pre), SelectionReversed: ed.caret < ed.anchor}
	}
	a, c := ed.selRange()
	return platform.TextState{Text: ed.text, SelStart: a, SelEnd: c, MarkStart: -1, MarkEnd: -1}
}

// imeBlocks lays out a multi-line field's non-empty document as painted,
// reusing its incremental Blocks cache.
func (w *windowRuntime) imeBlocks(n *node, ed *editState, st platform.TextState) (blk *text.Blocks, styles []Decoration, rev uint64) {
	th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
	b := &builder{w: w, th: th, fonts: w.app.fonts, scale: w.scale, textScale: w.presentedTextScale()}
	segs := w.editorDecorations(n, ed.text)
	width := n.layoutContent(w.scale).Width
	if st.MarkStart >= 0 {
		if pre, pc := w.preeditIn(n); pre != "" && st.Text != "" {
			_, _, _, blk, styles, rev = b.areaPreeditBlocks(n, ed, ed.text, segs, pre, pc, width)
			return blk, styles, rev
		}
		a, c := ed.selRange()
		runs, decos := editorRuns(segs, a, c, st.MarkEnd-st.MarkStart)
		optSt, opt := b.areaTextOptions(n, width)
		return b.fonts.NewBlocks(st.Text, runs, optSt, opt), decos, 0
	}
	return b.areaBlocks(n, ed, ed.text, segs, width)
}

func (w *windowRuntime) imeState() (platform.TextState, bool) {
	n, ed := w.imeField()
	if ed == nil {
		return platform.TextState{}, false
	}
	return w.imeDoc(n, ed), true
}

func (w *windowRuntime) imeRect(start, end int) (x, y, wd, h float32, ok bool) {
	box, _, _, ok := (*platformHandler)(w).TextRectRange(start, end)
	return box.X, box.Y, box.W, box.H, ok
}

// TextRectRange implements platform.TextRectRangeHandler.
func (h *platformHandler) TextRectRange(start, end int) (platform.Rect, int, int, bool) {
	w := h.rt()
	n, ed := w.imeField()
	if ed == nil {
		return platform.Rect{}, 0, 0, false
	}
	st := w.imeDoc(n, ed)
	start = runeFloor(st.Text, max(0, min(start, len(st.Text))))
	end = runeFloor(st.Text, max(start, min(end, len(st.Text))))
	x, y, width, height, last := w.imeFieldRect(n, ed, st, start, end)
	d := w.presented.window(n).shift
	return platform.Rect{X: x + d.X, Y: y + d.Y, W: width, H: height}, start, last, true
}

// imeFieldRect is imeRect in n's space.
func (w *windowRuntime) imeFieldRect(n *node, ed *editState, st platform.TextState, start, end int) (x, y, wd, h float32, last int) {
	s := w.scale / n.zoom // paragraph to window pixels
	if !n.tf.multiline {
		line, at, ox, top, lh := w.imeFieldLine(n, ed, st)
		if line == nil {
			return ox, top, 0, lh, start
		}
		x0, x1, size := rangeSpan(line, at(start), at(end), st.Text[start:end])
		return ox + x0/s, top, max(0, x1-x0) / s, lh, start + size
	}
	cb, scrollY := n.contentBox(), n.scroll.Y*w.scale
	if st.Text == "" {
		th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
		b := &builder{w: w, th: th, fonts: w.app.fonts, scale: w.scale, textScale: w.presentedTextScale()}
		p := b.areaPlaceholderLayout(n, n.layoutContent(w.scale).Width)
		cx := placeholderStartCaretX(p, w.areaShift(n))
		return cb.X + (cx-ed.scrollX)/s, cb.Y - scrollY/s, 0, p.LineHeight / s, start
	}
	blk, _, _ := w.imeBlocks(n, ed, st)
	for bl := range blk.Lines(start, start) {
		end = max(start, min(end, bl.Start+bl.Line.End))
		x0, x1, size := rangeSpan(bl.Line, start-bl.Start, end-bl.Start, st.Text[start:end])
		shift := w.areaShift(n)(bl.Line)
		return cb.X + (shift+x0-ed.scrollX)/s, cb.Y + (bl.Top-scrollY)/s, max(0, x1-x0) / s, bl.Line.Height / s, start + size
	}
	x, _ = blk.Caret(start, text.AffinityStrong, w.areaShift(n))
	return cb.X + (x-ed.scrollX)/s, cb.Y + (blk.Height()-scrollY)/s, 0, blk.LineHeight() / s, start
}

// rangeSpan reports the first visual interval in reading order and the
// length it covers in source bytes (even when the line shows bullets).
func rangeSpan(line *text.Line, start, end int, source string) (x0, x1 float32, size int) {
	if start == end {
		x := line.CaretX(start)
		return x, x, 0
	}
	extents := line.RangeExtents(start, end)
	if len(extents) == 0 {
		x := line.CaretX(start)
		return x, x, 0
	}
	if len(extents) == 1 {
		return extents[0].Left, extents[0].Right, len(source)
	}
	// Only mixed directions can split the range. Walk graphemes in
	// logical order until the first one outside the leading interval.
	lead := line.CaretXAffinity(start, text.AffinityAfter)
	first := extents[0]
	for _, e := range extents {
		if e.Left <= lead && lead <= e.Right {
			first = e
			break
		}
	}
	offsets := text.GraphemeBoundaries(source)
	for i := range offsets {
		offsets[i] += start
	}
	i := 0
	for box := range line.RangeBoxes(offsets) {
		if box.Left < first.Left || box.Right > first.Right {
			break
		}
		i++
	}
	return first.Left, first.Right, offsets[i] - start
}

// imeFieldLine lays out the document st of single-line field n as
// paintField draws it. It returns the line (nil when there is none), the
// map from offsets of st.Text to offsets of the drawn text, the x of the
// line's origin, and the top and height of the line's box (logical window
// coordinates). An empty document draws the placeholder, before which the
// caret sits at the start edge.
func (w *windowRuntime) imeFieldLine(n *node, ed *editState, st platform.TextState) (line *text.Line, at func(int) int, x, top, h float32) {
	th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
	b := &builder{w: w, th: th, fonts: w.app.fonts, scale: w.scale, textScale: w.presentedTextScale()}
	shown, at, _ := fieldShown(n, st.Text)
	p := b.fieldLayout(n, shown)
	cb, s := n.fieldBox(), w.scale/n.zoom
	top, h = cb.Y+(cb.Height*s-p.LineHeight)/2/s, p.LineHeight/s
	if len(p.Lines) == 0 {
		return nil, at, cb.X, top, h
	}
	line = &p.Lines[0]
	return line, at, cb.X + fieldOrigin(line, cb.Width*s, ed.scrollX)/s, top, h
}

func (w *windowRuntime) imeIndexAt(x, y float32) int {
	n, ed := w.imeField()
	if ed == nil {
		return -1
	}
	q := w.presented.window(n).unmap(Point{x, y}) // to n's space
	if x, y = q.X, q.Y; !n.bounds.Contains(q) {
		return -1
	}
	st := w.imeDoc(n, ed)
	cb, s := n.contentBox(), w.scale/n.zoom
	if !n.tf.multiline {
		line, _, ox, _, _ := w.imeFieldLine(n, ed, st)
		if line == nil || st.Text == "" {
			return 0
		}
		i, _ := line.IndexAtX((x - ox) * s)
		if n.tf.secure {
			i = secureIndex(st.Text, i) // the line holds bullets
		}
		return i
	}
	if st.Text == "" {
		return 0
	}
	blk, _, _ := w.imeBlocks(n, ed, st)
	i, _ := blk.IndexAt((x-cb.X)*s+ed.scrollX, (y-cb.Y)*s+n.scroll.Y*w.scale, w.areaShift(n))
	return i
}

// replaceText replaces committed text of the focused self-drawn field for
// an input method (platform.Handler.ReplaceText), as typed.
func (w *windowRuntime) replaceText(start, end int, s string) {
	if w.isClosingOrClosed() {
		return
	}
	if w.inInternalOrPreCommit() && w.committingCompositionDepth == 0 {
		w.enqueuePendingReplaceText(start, end, s)
		return
	}
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	editScope := w.enterNativeEdit()
	defer w.abortNativeEdit(editScope)
	w.replaceTextBody(start, end, s)
	w.finishNativeEdit(editScope)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) replaceTextBody(start, end int, s string) {
	w.imeCommitPending = false
	n, ed := w.imeField()
	if ed == nil || w.composing || n.tf.readOnly {
		return
	}
	t := ed.text
	if start < 0 || end < start || end > len(t) || runeFloor(t, start) != start || runeFloor(t, end) != end {
		return
	}
	if a := n.attrs; a != nil && a.dateSegment != nil {
		a.dateSegment.text(w.nodeContext(n), s)
		w.afterHandler(n.owner, causeEvent, n.id)
		return
	}
	s = sanitizeFor(n, s)
	if t[start:end] == s {
		return
	}
	ed.replaceRange(editTyping, start, end, s)
	w.fieldChanged(n, ed)
	if isEditor(n) && ed.text != t {
		w.requestCompletion(n, ed, TriggerTyping)
	}
}

// selectText selects committed text of the focused self-drawn field for an
// assistive technology (platform.Handler.SelectText), with the caret at
// end.
func (w *windowRuntime) selectText(start, end int) {
	if w.isClosingOrClosed() {
		return
	}
	if w.inInternalOrPreCommit() && w.committingCompositionDepth == 0 {
		w.enqueuePendingSelectText(start, end)
		return
	}
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	editScope := w.enterNativeEdit()
	defer w.abortNativeEdit(editScope)
	w.selectTextBody(start, end)
	w.finishNativeEdit(editScope)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) selectTextBody(start, end int) {
	n, ed := w.imeField()
	if ed == nil || w.composing {
		return
	}
	t := ed.text
	if start < 0 || end < 0 || start > len(t) || end > len(t) || runeFloor(t, start) != start || runeFloor(t, end) != end {
		return
	}
	// Preserve selection direction. A collapsed AX selection snaps back,
	// while a nonempty one includes each touched grapheme (ADR-049).
	switch {
	case start == end:
		start = text.PrevGrapheme(t, start+1)
		end = start
	case start < end:
		start, end = text.PrevGrapheme(t, start+1), text.NextGrapheme(t, end-1)
	default:
		start, end = text.NextGrapheme(t, start-1), text.PrevGrapheme(t, end+1)
	}
	if ed.anchor == start && ed.caret == end {
		return
	}
	if isEditor(n) {
		w.closeCompletion(n, ed)
	}
	ed.move(start, false)
	ed.move(end, true)
	w.markDirty()
}

// runeFloor moves byte offset i of s back to a character boundary.
func runeFloor(s string, i int) int {
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}
