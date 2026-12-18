package ui

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// editState is the self-drawn single-line editor model of a text field.
// Offsets are byte indexes on grapheme boundaries.
type editState struct {
	text   string
	caret  int
	anchor int
	// affinity picks where the caret is drawn when it sits between runs
	// of different directions (ADR-018): set by arrow keys, clicks and
	// typing, reset to strong by other moves.
	affinity      text.Affinity
	scrollX       float32 // physical pixels, from the paragraph's start edge
	goalX         float32 // preserved horizontal target (physical px) across vertical moves
	hasGoalX      bool
	lastProp      string // controlled prop n.value the editor was last synchronized with
	lastPropEpoch uint64 // boundary output generation of the last synchronized node
	binding       editBinding
	epoch         uint64 // unique per editState instance, set by windowRuntime
	textRevision  uint64 // incremented whenever text or selection changes

	lines      *editLines // initialized on the first multiline accessibility query
	undo, redo []editStep
	lastKind   editKind
	recording  bool
	pending    editPending // uncommitted edit snapshot for controlled rollback
	diff       editDiff    // bounded O(1) mutation history for incremental paragraph updates

	cmp completionState // Editor
}

const editDiffRingCap = 8

type editDiffSpan struct {
	rev    uint64
	start  int
	oldEnd int
	newEnd int
}

// editDiff tracks recent text mutations on editState as a compact fixed-size
// ring of pure values so multi-line layout caches can compute dirty paragraph
// ranges in O(1) without scanning large strings or retaining old texts.
type editDiff struct {
	rev      uint64
	validMin uint64
	head     uint8
	count    uint8
	ring     [editDiffRingCap]editDiffSpan
}

func (d *editDiff) recordReplace(start, oldEnd, newEnd int) {
	if d.count == 0 {
		d.validMin = d.rev
	} else if d.count == editDiffRingCap {
		d.validMin = d.rev + 1 - editDiffRingCap
	}
	d.rev++
	d.ring[d.head] = editDiffSpan{
		rev:    d.rev,
		start:  start,
		oldEnd: oldEnd,
		newEnd: newEnd,
	}
	d.head = (d.head + 1) % editDiffRingCap
	if d.count < editDiffRingCap {
		d.count++
	}
}

func (d *editDiff) invalidate() {
	d.rev++
	d.validMin = d.rev
	d.head = 0
	d.count = 0
	clear(d.ring[:])
}

func (d *editDiff) combinedSince(baseRev uint64) (start, oldEnd, newEnd int, ok bool) {
	if d.count == 0 || baseRev < d.validMin || baseRev >= d.rev {
		return 0, 0, 0, false
	}
	need := int(d.rev - baseRev)
	if need <= 0 || need > int(d.count) {
		return 0, 0, 0, false
	}
	idx := (int(d.head) - need + editDiffRingCap) % editDiffRingCap
	first := d.ring[idx]
	if first.rev != baseRev+1 {
		return 0, 0, 0, false
	}
	start, oldEnd, newEnd = first.start, first.oldEnd, first.newEnd
	for i := 1; i < need; i++ {
		next := d.ring[(idx+i)%editDiffRingCap]
		start = min(start, next.start)
		oldEnd += max(0, next.oldEnd-newEnd)
		newEnd = next.newEnd + max(0, newEnd-next.oldEnd)
	}
	return start, oldEnd, newEnd, true
}

type editUndoDeltaKind uint8

const (
	editDeltaNone editUndoDeltaKind = iota
	editDeltaMerge
	editDeltaPush
	editDeltaUndo
	editDeltaRedo
)

// editUndoDelta captures the minimal inverse operation needed to revert one
// undo/redo/lines mutation without copying the entire undo stack.
type editUndoDelta struct {
	kind             editUndoDeltaKind
	shifted          bool
	linesShifted     bool
	linesSynthetic   bool
	prevLinesUndoLen int
	step             *editStep
	savedRedo        []editStep
	linesDropped     []lineSplice
	linesSavedRedo   [][]lineSplice
}

// editPending holds the pre-edit snapshot anchored at lastProp so synchronous
// or rebuild-time controlled rejection restores text, caret, selection, scroll
// and full Undo/Redo history without polluting the undo stack. The common
// single-edit path uses the inline first slot with zero heap allocation;
// multi-edit bursts before a frame commit spill into more.
type editPending struct {
	active    bool
	text      string
	caret     int
	anchor    int
	affinity  text.Affinity
	scrollX   float32
	lastKind  editKind
	recording bool
	linesIDs  []uint64

	hasFirst bool
	first    editUndoDelta
	more     []editUndoDelta
}

func (p *editPending) pushDelta(d editUndoDelta) {
	if !p.hasFirst {
		p.first, p.hasFirst = d, true
		return
	}
	p.more = append(p.more, d)
}

func (p *editPending) clone() editPending {
	out := *p
	if p.hasFirst {
		out.first = p.first.clone()
	}
	if len(p.more) > 0 {
		out.more = make([]editUndoDelta, len(p.more))
		for i := range p.more {
			out.more[i] = p.more[i].clone()
		}
	}
	return out
}

func cloneEditSteps(src []editStep) []editStep {
	if len(src) == 0 {
		return nil
	}
	out := make([]editStep, len(src))
	for i := range src {
		out[i] = src[i]
		out[i].more = slices.Clone(src[i].more)
	}
	return out
}

func (d editUndoDelta) clone() editUndoDelta {
	out := d
	if d.step != nil {
		s := *d.step
		s.more = slices.Clone(d.step.more)
		out.step = &s
	}
	out.savedRedo = cloneEditSteps(d.savedRedo)
	if len(d.linesDropped) > 0 {
		out.linesDropped = slices.Clone(d.linesDropped)
	}
	if len(d.linesSavedRedo) > 0 {
		out.linesSavedRedo = make([][]lineSplice, len(d.linesSavedRedo))
		for i, g := range d.linesSavedRedo {
			out.linesSavedRedo[i] = slices.Clone(g)
		}
	}
	return out
}

func (e *editState) capturePendingBase() {
	if e.pending.active {
		return
	}
	p := editPending{
		active:    true,
		text:      e.text,
		caret:     e.caret,
		anchor:    e.anchor,
		affinity:  e.affinity,
		scrollX:   e.scrollX,
		lastKind:  e.lastKind,
		recording: e.recording,
	}
	if e.lines != nil {
		p.linesIDs = e.lines.ids
	}
	e.pending = p
}

func (e *editState) clearPending() {
	if !e.pending.active {
		return
	}
	clear(e.pending.first.savedRedo)
	for i := range e.pending.more {
		clear(e.pending.more[i].savedRedo)
	}
	clear(e.pending.more)
	e.pending = editPending{}
}

func (e *editState) revertUndoDelta(d *editUndoDelta, revertLines bool) {
	switch d.kind {
	case editDeltaMerge:
		if len(e.undo) > 0 && d.step != nil {
			cur := &e.undo[len(e.undo)-1]
			if len(cur.more) > len(d.step.more) {
				clear(cur.more[len(d.step.more):])
			}
			*cur = *d.step
		}
		if revertLines && e.lines != nil && len(e.lines.undo) > 0 && d.prevLinesUndoLen >= 0 {
			i := len(e.lines.undo) - 1
			if len(e.lines.undo[i]) > d.prevLinesUndoLen {
				e.lines.undo[i] = e.lines.undo[i][:d.prevLinesUndoLen]
			}
		}
	case editDeltaPush:
		if n := len(e.undo); n > 0 {
			e.undo[n-1] = editStep{}
			e.undo = e.undo[:n-1]
		}
		if d.shifted && d.step != nil {
			e.undo = append(e.undo, editStep{})
			copy(e.undo[1:], e.undo[:len(e.undo)-1])
			e.undo[0] = *d.step
		}
		e.redo = d.savedRedo
		if revertLines && e.lines != nil {
			if n := len(e.lines.undo); n > 0 {
				e.lines.undo[n-1] = nil
				e.lines.undo = e.lines.undo[:n-1]
			}
			if d.linesShifted {
				e.lines.undo = append(e.lines.undo, nil)
				copy(e.lines.undo[1:], e.lines.undo[:len(e.lines.undo)-1])
				e.lines.undo[0] = d.linesDropped
			}
			e.lines.redo = d.linesSavedRedo
		}
	case editDeltaUndo:
		if n := len(e.redo); n > 0 {
			step := e.redo[n-1]
			e.redo[n-1] = editStep{}
			e.redo = e.redo[:n-1]
			e.undo = append(e.undo, step)
		}
		if revertLines && e.lines != nil {
			if n := len(e.lines.redo); n > 0 {
				group := e.lines.redo[n-1]
				e.lines.redo[n-1] = nil
				e.lines.redo = e.lines.redo[:n-1]
				if !d.linesSynthetic {
					e.lines.undo = append(e.lines.undo, group)
				}
			}
		}
	case editDeltaRedo:
		if n := len(e.undo); n > 0 {
			step := e.undo[n-1]
			e.undo[n-1] = editStep{}
			e.undo = e.undo[:n-1]
			e.redo = append(e.redo, step)
		}
		if revertLines && e.lines != nil {
			if n := len(e.lines.undo); n > 0 {
				group := e.lines.undo[n-1]
				e.lines.undo[n-1] = nil
				e.lines.undo = e.lines.undo[:n-1]
				if !d.linesSynthetic {
					e.lines.redo = append(e.lines.redo, group)
				}
			}
		}
	}
}

// rollbackPending restores the pre-edit snapshot if it matches prop, keeping
// prior caret, selection, scroll offset and full Undo/Redo history intact.
func (e *editState) rollbackPending(prop string) bool {
	if !e.pending.active || e.pending.text != prop {
		return false
	}
	p := e.pending
	e.pending = editPending{}
	revertLines := p.linesIDs != nil
	for i := len(p.more) - 1; i >= 0; i-- {
		e.revertUndoDelta(&p.more[i], revertLines)
	}
	if p.hasFirst {
		e.revertUndoDelta(&p.first, revertLines)
	}
	e.text = p.text
	e.caret, e.anchor, e.affinity = p.caret, p.anchor, p.affinity
	e.scrollX = p.scrollX
	e.lastKind, e.recording = p.lastKind, p.recording
	if e.lines != nil {
		if p.linesIDs != nil {
			// AX may already have observed provisional lines. Never rewind the allocator.
			e.lines.ids = p.linesIDs
		} else {
			// Lazily initialized during pending against uncommitted text:
			// realign line IDs and history to the rolled-back base text.
			e.lines.reset(p.text)
		}
	}
	e.touch()
	e.diff.invalidate()
	return true
}

type editSelection struct {
	caret, anchor int
}

type editStep struct {
	before, after editSelection
	first         editChange
	more          []editChange
	hasChange     bool
}

type editChange struct {
	start         int
	before, after editBytes
}

// editBytes keeps short edits inline and owns longer text. Retaining a
// substring of a document here would keep its entire backing allocation.
type editBytes struct {
	small [16]byte
	size  uint8
	large string
}

func saveEditBytes(s string) editBytes {
	if len(s) > len(editBytes{}.small) {
		return editBytes{large: strings.Clone(s)}
	}
	data := editBytes{size: uint8(len(s))}
	copy(data.small[:], s)
	return data
}

func (s *editBytes) length() int {
	return int(s.size) + len(s.large)
}

func (s *editBytes) splice(value string, start, end int) string {
	if s.large != "" {
		return value[:start] + s.large + value[end:]
	}
	return value[:start] + string(s.small[:s.size]) + value[end:]
}

type editKind uint8

const (
	editNone editKind = iota
	editTyping
	editDeleting
	editOther
)

const maxUndo = 200

// record starts an edit, sharing the last step for consecutive typing or
// deletion. replace records the bytes and finishEdit captures the selection.
func (e *editState) record(kind editKind) {
	e.capturePendingBase()
	e.recording = true
	if kind == e.lastKind && kind != editOther && len(e.undo) > 0 {
		prev := e.undo[len(e.undo)-1]
		prevLinesLen := -1
		if e.lines != nil && len(e.lines.undo) > 0 {
			prevLinesLen = len(e.lines.undo[len(e.lines.undo)-1])
		}
		e.pending.pushDelta(editUndoDelta{
			kind:             editDeltaMerge,
			prevLinesUndoLen: prevLinesLen,
			step:             &prev,
		})
		return
	}
	delta := editUndoDelta{kind: editDeltaPush}
	if e.lines != nil {
		delta.linesShifted, delta.linesDropped, delta.linesSavedRedo = e.lines.recordTracked()
	}
	selection := editSelection{e.caret, e.anchor}
	if len(e.undo) == maxUndo {
		// The last slots hit the limit only after appending to a grown slice.
		// Clear the old entry so removed text no longer has a reference.
		dropped := e.undo[0]
		delta.shifted, delta.step = true, &dropped
		e.undo[0] = editStep{}
		e.undo = e.undo[1:]
	}
	e.undo = append(e.undo, editStep{before: selection, after: selection})
	if len(e.redo) > 0 {
		delta.savedRedo = e.redo
		e.redo = nil
	}
	e.pending.pushDelta(delta)
	e.lastKind = kind
}

func (e *editState) finishEdit() {
	if e.recording && len(e.undo) != 0 {
		e.undo[len(e.undo)-1].after = editSelection{e.caret, e.anchor}
	}
	e.recording = false
}

// replayChange returns a splice in playback order. Undo reverses both
// the order of the changes and the direction of each replacement.
func (step *editStep) replayChange(i int, undo bool) (int, int, *editBytes) {
	if undo {
		i = len(step.more) - i
	}
	c := &step.first
	if i != 0 {
		c = &step.more[i-1]
	}
	if undo {
		return c.start, c.after.length(), &c.before
	}
	return c.start, c.before.length(), &c.after
}

// replay groups adjacent typing, backspaces and forward deletes. Keep the
// original changes intact for rollback and the parallel hard-line history.
func (e *editState) replay(step *editStep, undo bool) {
	for i := 0; i <= len(step.more); {
		start, remove, insert := step.replayChange(i, undo)
		size, reverse := insert.length(), false
		j := i + 1
		for ; j <= len(step.more); j++ {
			at, del, add := step.replayChange(j, undo)
			if size == 0 && add.length() == 0 && (at == start || at+del == start) {
				start, remove = at, remove+del
				continue
			}
			// Undoing forward deletes inserts each chunk before the last.
			if remove != 0 || del != 0 || (at != start && at != start+size) ||
				(j > i+1 && reverse != (at == start)) {
				break
			}
			reverse = at == start
			size += add.length()
		}
		end := start + remove
		if j == i+1 || size == 0 {
			e.text = insert.splice(e.text, start, end)
		} else {
			var b strings.Builder
			b.Grow(len(e.text) - remove + size)
			b.WriteString(e.text[:start])
			for k := i; k < j; k++ {
				idx := k
				if reverse {
					idx = j - 1 - (k - i)
				}
				_, _, part := step.replayChange(idx, undo)
				if part.large != "" {
					b.WriteString(part.large)
				} else {
					b.Write(part.small[:part.size])
				}
			}
			b.WriteString(e.text[end:])
			e.text = b.String()
		}
		e.diff.recordReplace(start, end, start+size)
		i = j
	}
}

func (e *editState) restore(from, to *[]editStep) bool {
	e.finishEdit()
	n := len(*from)
	if n == 0 {
		return false
	}
	e.capturePendingBase()
	step := (*from)[n-1]
	(*from)[n-1] = editStep{}
	*from = (*from)[:n-1]
	*to = append(*to, step)

	undo := from == &e.undo
	if step.hasChange {
		e.replay(&step, undo)
	}
	selection := step.after
	if undo {
		selection = step.before
	}
	delta := editUndoDelta{kind: editDeltaRedo}
	if undo {
		delta.kind = editDeltaUndo
	}
	if e.lines != nil {
		delta.linesSynthetic = e.lines.restoreTracked(undo, e.text)
	}
	e.pending.pushDelta(delta)
	e.caret, e.anchor, e.affinity = selection.caret, selection.anchor, text.AffinityStrong
	e.hasGoalX = false
	e.lastKind = editNone
	e.touch()
	return true
}

func (e *editState) reset(v string) {
	if e.lines != nil {
		if e.text != v {
			start, oldEnd, newEnd := changedRange(e.text, v)
			change := structuralEdit(e.text, start, oldEnd, v[start:newEnd], false)
			e.lines.ids = e.lines.apply(e.lines.ids, change)
		}
		e.lines.undo, e.lines.redo = nil, nil
	}
	e.text, e.lastProp = v, v
	e.caret, e.anchor, e.affinity = len(v), len(v), text.AffinityStrong
	e.scrollX, e.hasGoalX = 0, false
	e.undo, e.redo, e.lastKind, e.recording = nil, nil, editNone, false
	e.clearPending()
	e.cmp = completionState{seq: e.cmp.seq + 1, sel: -1}
	e.touch()
	e.diff.invalidate()
}

func (e *editState) touch() {
	if e != nil {
		e.textRevision++
	}
}

func (e *editState) hasSelection() bool { return e.caret != e.anchor }

func (e *editState) selRange() (int, int) {
	if e.caret < e.anchor {
		return e.caret, e.anchor
	}
	return e.anchor, e.caret
}

func (e *editState) selected() string {
	a, b := e.selRange()
	return e.text[a:b]
}

// An edit can join the inserted bytes to the following grapheme (or join
// the two sides of a deletion). Only the caret moves to the far boundary:
// history, hard lines and layout diffs still describe the exact byte splice.
func (e *editState) collapseAfter(at int) {
	at = text.NextGrapheme(e.text, at-1)
	e.caret, e.anchor, e.affinity = at, at, text.AffinityBefore
	e.hasGoalX = false
}

// replaceRange accepts a completion or a range edit. An identical completion
// still places the caret but must not push history or discard redo.
func (e *editState) replaceRange(kind editKind, start, end int, s string) bool {
	if e.text[start:end] == s {
		e.collapseAfter(start + len(s))
		e.touch()
		return false
	}
	e.record(kind)
	e.replace(start, end, s)
	return true
}

func (e *editState) replace(start, end int, replacement string) {
	if e.recording && len(e.undo) != 0 && e.text[start:end] != replacement {
		step := &e.undo[len(e.undo)-1]
		change := editChange{start, saveEditBytes(e.text[start:end]), saveEditBytes(replacement)}
		if step.hasChange {
			step.more = append(step.more, change)
		} else {
			step.first, step.hasChange = change, true
		}
	}
	if e.lines != nil {
		e.lines.replace(e.text, start, end, replacement)
	}
	e.text = e.text[:start] + replacement + e.text[end:]
	e.diff.recordReplace(start, end, start+len(replacement))
	e.collapseAfter(start + len(replacement))
	e.touch()
}

func (e *editState) insert(s string) {
	a, b := e.selRange()
	e.replace(a, b, s)
}

func (e *editState) deleteBackward() {
	if e.hasSelection() {
		e.insert("")
		return
	}
	if e.caret == 0 {
		return
	}
	p := text.PrevGrapheme(e.text, e.caret)
	e.replace(p, e.caret, "")
}

func (e *editState) deleteForward() {
	if e.hasSelection() {
		e.insert("")
		return
	}
	if e.caret >= len(e.text) {
		return
	}
	n := text.NextGrapheme(e.text, e.caret)
	e.replace(e.caret, n, "")
}

func (e *editState) move(to int, extend bool) {
	e.lastKind = editNone
	e.hasGoalX = false
	prevCaret, prevAnchor := e.caret, e.anchor
	e.caret = max(0, min(len(e.text), to))
	e.affinity = text.AffinityStrong
	if !extend {
		e.anchor = e.caret
	}
	if e.caret != prevCaret || e.anchor != prevAnchor {
		e.touch()
	}
}

// moveEnd moves the caret to the end of a line, at the line's end edge
// on screen.
func (e *editState) moveEnd(to int, extend bool) {
	e.move(to, extend)
	e.affinity = text.AffinityAfter
}

func (e *editState) left(extend bool) {
	if e.hasSelection() && !extend {
		a, _ := e.selRange()
		e.move(a, false)
		return
	}
	e.move(text.PrevGrapheme(e.text, e.caret), extend)
}

func (e *editState) right(extend bool) {
	if e.hasSelection() && !extend {
		_, b := e.selRange()
		e.move(b, false)
		return
	}
	e.move(text.NextGrapheme(e.text, e.caret), extend)
}

func (e *editState) selectAll() {
	prevCaret, prevAnchor := e.caret, e.anchor
	e.anchor, e.caret, e.affinity = 0, len(e.text), text.AffinityStrong
	e.hasGoalX = false
	e.lastKind = editNone // typing over the selection is a new undo step
	if e.caret != prevCaret || e.anchor != prevAnchor {
		e.touch()
	}
}

// fieldOrigin returns the x of the origin of a single-line field's line
// from the left of its content box, width wide (physical px): the line
// starts at its paragraph's start edge, the right one for right-to-left
// text, and scroll moves it towards its end edge.
func fieldOrigin(line *text.Line, width, scroll float32) float32 {
	if line.RightToLeft {
		return width - line.Width - scroll
	}
	return -scroll
}

func scrollHorizontalToCaret(scroll, cx, lineW, width float32, rtl bool) float32 {
	pad := min(float32(2), max(0, width))
	left, right := float32(0), max(0, width-pad)
	lo, hi := float32(0), max(0, lineW-width+pad)
	if rtl {
		left, right = pad, width
		lo, hi = min(0, width-lineW-pad), 0
	}
	if cx-scroll > right {
		scroll = cx - right
	}
	if cx-scroll < left {
		scroll = cx - left
	}
	return min(max(scroll, lo), hi)
}

// ensureVisible scrolls horizontally so the caret at byte offset caret of
// line, with affinity a, stays inside width. Two pixels stay free at the
// end edge for the caret after the text.
func (e *editState) ensureVisible(line *text.Line, caret int, a text.Affinity, width float32) {
	cx := fieldOrigin(line, width, 0) + line.CaretXAffinity(caret, a)
	e.scrollX = scrollHorizontalToCaret(e.scrollX, cx, line.Width, width, line.RightToLeft)
}

// sanitizeLine is also called before preeditInput knows the field kind.
// Multi-line preedit keeps Unicode hard breaks for marked AX lines (D1404).
func sanitizeLine(s string) string {
	if !strings.ContainsAny(s, "\x00\r\n\t") {
		return s
	}
	r := strings.NewReplacer("\x00", "", "\r\n", " ", "\r", " ", "\n", " ", "\t", " ")
	return r.Replace(s)
}

// sanitizeSingleLine uses the same hard breaks as layout. The shared
// normalization folds CRLF to one space before processing other breaks.
func sanitizeSingleLine(s string) string {
	return strings.Map(func(r rune) rune {
		if text.IsLineBreak(r) {
			return ' '
		}
		return r
	}, sanitizeLine(s))
}

// bullet is drawn for every rune of a secure field's text.
const bullet = "\u2022"

// secureShown returns what a secure field draws for s: one bullet per rune.
func secureShown(s string) string { return strings.Repeat(bullet, utf8.RuneCountInString(s)) }

// secureOffset maps byte offset i of s to the matching offset of
// secureShown(s).
func secureOffset(s string, i int) int {
	return utf8.RuneCountInString(s[:max(0, min(i, len(s)))]) * len(bullet)
}

// secureIndex maps offset i of secureShown(s) back to s, at the start of
// the grapheme holding that rune (a grapheme may span several bullets).
func secureIndex(s string, i int) int {
	if i < len(bullet) || s == "" {
		return 0
	}
	end := 0
	for r := i / len(bullet); r > 0 && end < len(s); r-- {
		_, size := utf8.DecodeRuneInString(s[end:])
		end += size
	}
	if end >= len(s) {
		return len(s)
	}
	return text.PrevGrapheme(s, end+1)
}

// editKey applies editing keys to a focused self-drawn field.
func (w *windowRuntime) editKey(n *node, e KeyEvent, cmd platform.EditCommand) bool {
	// The input method owns the selection until it commits or cancels.
	if w.composing {
		return false
	}
	ed := w.fieldEdit(n)
	if ed == nil {
		return false
	}
	if !isEditor(n) {
		return w.applyEditKey(n, ed, e, cmd)
	}
	// Menu commands enter here directly, bypassing editorKey's shortcuts.
	before, caret, anchor := ed.text, ed.caret, ed.anchor
	if !w.applyEditKey(n, ed, e, cmd) {
		return false
	}
	switch {
	case ed.text != before && (e.Key == "backspace" || e.Key == "delete") && resolveEditCommand(e, cmd) != platform.EditCommandKillToParagraphEnd:
		w.requestCompletion(n, ed, TriggerDeleting)
	case ed.text != before || ed.caret != caret || ed.anchor != anchor || e.Key == "v" && e.Mods == modKey():
		w.closeCompletion(n, ed)
	}
	return true
}

func (w *windowRuntime) applyEditKey(n *node, ed *editState, e KeyEvent, cmd platform.EditCommand) bool {
	resolved := resolveEditCommand(e, cmd)
	if n.tf.readOnly && editsText(n, e, resolved) {
		// Not an edit here: OnKeyDown and key bindings may have it. Enter
		// in a text area is text, though, so it does nothing.
		return n.tf.multiline && e.Key == "enter" && e.Mods == 0
	}
	if resolved != platform.EditCommandKillToParagraphEnd {
		w.app.resetKillAppend()
	}
	if resolved != platform.EditCommandNone {
		return w.applyEditCommand(n, ed, resolved)
	}
	if n.tf.multiline && w.areaKey(n, ed, e, resolved) {
		return true
	}
	if n.tf.number != nil && !n.tf.readOnly && e.Mods == 0 && w.numberKey(n, e) {
		return true
	}
	if n.tf.onKey != nil && n.tf.onKey(w.nodeContext(n), e) {
		w.refreshField(n, causeEvent)
		return true
	}
	shift := e.Mods&ModShift != 0
	plain := e.Mods&^ModShift == 0
	mod := modKey()
	caret, anchor, affinity := ed.caret, ed.anchor, ed.affinity
	switch {
	case (e.Key == "left" || e.Key == "right") && plain:
		w.arrow(n, ed, e.Key == "right", shift)
	case (e.Key == "left" || e.Key == "right") && e.Mods&^ModShift == wordMod():
		// Words are found in reading order: towards the line's end when
		// the arrow points that way on screen.
		ed.moveWord(e.Key == "right" != w.caretRightToLeft(n, ed), shift, n.tf.secure)
	case (e.Key == "backspace" || e.Key == "delete") && e.Mods == wordMod():
		if ed.hasSelection() || (e.Key == "backspace" && ed.caret > 0) || (e.Key == "delete" && ed.caret < len(ed.text)) {
			ed.record(editDeleting)
			ed.deleteWord(e.Key == "delete", n.tf.secure)
			w.fieldChanged(n, ed)
		}
		return true
	case (e.Key == "backspace" || e.Key == "delete") && e.Mods == ModCmd:
		target := 0
		if e.Key == "delete" {
			target = len(ed.text)
		}
		if ed.hasSelection() || target != ed.caret {
			ed.record(editDeleting)
			if !ed.hasSelection() {
				ed.move(target, true)
			}
			ed.insert("")
			w.fieldChanged(n, ed)
		}
		return true
	case (e.Key == "left" || e.Key == "right") && e.Mods&^ModShift == ModCmd:
		// macOS: Command-arrows go to the line's end on that side of
		// the screen.
		if e.Key == "right" != w.caretRightToLeft(n, ed) {
			ed.moveEnd(len(ed.text), shift)
		} else {
			ed.move(0, shift)
		}
	case (e.Key == "home" || e.Key == "end") && plain && macTextKeys:
		// macOS: Home and End scroll without moving the caret (areaKey
		// scrolls a multi-line field); a single-line field keeps its caret
		// in view, so they leave it in place. Shift selects to there.
		if !shift {
			return true
		}
		if e.Key == "home" {
			ed.move(0, true)
		} else {
			ed.moveEnd(len(ed.text), true)
		}
	case (e.Key == "home" || e.Key == "up") && plain, e.Key == "up" && e.Mods&^ModShift == ModCmd,
		e.Key == "home" && e.Mods&^ModShift == ModCtrl && !macTextKeys:
		// Command-Up on macOS, Control-Home elsewhere: the text's start.
		ed.move(0, shift)
	case (e.Key == "end" || e.Key == "down") && plain, e.Key == "down" && e.Mods&^ModShift == ModCmd,
		e.Key == "end" && e.Mods&^ModShift == ModCtrl && !macTextKeys:
		ed.moveEnd(len(ed.text), shift)
	case e.Key == "z" && e.Mods == mod, e.Key == "y" && e.Mods == ModCtrl && mod == ModCtrl:
		if e.Key == "z" && ed.restore(&ed.undo, &ed.redo) || e.Key == "y" && ed.restore(&ed.redo, &ed.undo) {
			w.fieldChanged(n, ed)
		}
		return true
	case e.Key == "z" && e.Mods == mod|ModShift:
		if ed.restore(&ed.redo, &ed.undo) {
			w.fieldChanged(n, ed)
		}
		return true
	case e.Key == "backspace" && plain:
		if ed.hasSelection() || ed.caret > 0 {
			ed.record(editDeleting)
			ed.deleteBackward()
			w.fieldChanged(n, ed)
		}
		return true
	case e.Key == "delete" && plain:
		if ed.hasSelection() || ed.caret < len(ed.text) {
			ed.record(editDeleting)
			ed.deleteForward()
			w.fieldChanged(n, ed)
		}
		return true
	case e.Key == "a" && e.Mods == mod:
		ed.selectAll()
	case (e.Key == "c" || e.Key == "x") && e.Mods == mod && n.tf.secure:
		return true // a password is never copied; the key is consumed like any edit
	case e.Key == "c" && e.Mods == mod:
		if ed.hasSelection() {
			w.app.writeClipboardText(ed.selected())
		}
	case e.Key == "x" && e.Mods == mod:
		if ed.hasSelection() {
			if err := w.app.writeClipboardText(ed.selected()); err != nil {
				w.app.reportError(err)
				return true
			}
			ed.record(editOther)
			ed.insert("")
			w.fieldChanged(n, ed)
		}
		return true
	case e.Key == "v" && e.Mods == mod:
		if w.pasteHook(n) {
			return true
		}
		if s, ok := w.app.readClipboard(); ok {
			s = sanitizeFor(n, s)
			if ed.selected() != s {
				ed.record(editOther)
				ed.insert(s)
				w.fieldChanged(n, ed)
			}
		}
		return true
	case e.Key == "enter" && e.Mods == 0:
		if n.tf.onSubmit == nil && n.action == nil && n.role != RoleSearchBox {
			// Implicit submission (as in an HTML form): a field with
			// nothing to submit passes Enter to its ancestors, so a
			// Dialog confirms. Consumed either way: the key is not text.
			w.bubbleKeyDown(w.presented.parent(n), e)
			return true
		}
		w.submitField(n)
		return true
	default:
		// Escape is not an editing key: it reaches key bindings and
		// OnKeyDown (closing a dialog) before it clears focus.
		return false
	}
	// A key that moves the caret reveals it; Select All leaves the
	// visible text in place.
	if (ed.caret != caret || ed.anchor != anchor || ed.affinity != affinity) && !(e.Key == "a" && e.Mods == mod) {
		w.requestAreaCaret(n, ed, 0)
	}
	w.markDirty()
	return true
}

// pasteHook runs the field's OnPaste and reports whether it handled the
// paste.
func (w *windowRuntime) pasteHook(n *node) bool {
	if n.tf == nil || n.tf.onPaste == nil {
		return false
	}
	handled := n.tf.onPaste(w.nodeContext(n), w.app.ClipboardFormats())
	w.afterHandler(n.owner, causeEvent, n.id)
	return handled
}

// editsText reports whether editKey would change field n's text for e
// (deleting, cutting, pasting, undoing, a newline, tab indent, or editing command).
func editsText(n *node, e KeyEvent, cmd platform.EditCommand) bool {
	if isEditingCommand(resolveEditCommand(e, cmd)) {
		return true
	}
	mod := modKey()
	switch {
	case e.Key == "backspace" || e.Key == "delete":
		return true
	case (e.Key == "x" || e.Key == "v" || e.Key == "z") && e.Mods&^ModShift == mod:
		return true
	case e.Key == "y" && e.Mods == ModCtrl:
		return true
	case n.tf.multiline && n.tf.acceptsTab && e.Key == KeyTab && e.Mods&^ModShift == 0:
		return true
	}
	return e.Key == "enter" && e.Mods == 0 && n.tf.multiline
}

// fieldChanged publishes a committed interactive edit through Bind and
// OnChange, and rolls back the uncommitted snapshot synchronously when no
// enclosing component or View boundary becomes dirty.
func (w *windowRuntime) fieldChanged(n *node, ed *editState) {
	w.fieldChangedTo(n, ed, nil)
}

func (w *windowRuntime) fieldChangedTo(n *node, ed *editState, dst *[]postCommitEvent) {
	ed.finishEdit()
	if n == nil || n.tf == nil {
		return
	}
	w.discardFieldPreedit(n)
	if n.disabled || n.tf.readOnly {
		// A platform blur commit may have staged the edit before checking
		// whether the field is still writable.
		ed.rollbackPending(ed.pending.text)
		return
	}
	if nf := n.tf.number; nf != nil {
		if nf.state != nil {
			nf.state.text = ed.text
			nf.state.edited = true
		}
		ed.lastProp = ed.text
		ed.clearPending()
		w.refreshField(n, causeEvent)
		return
	}
	next := ed.text
	// Before OnChange, so a ScrollTo it makes comes later and wins.
	w.requestAreaCaret(n, ed, 0)
	ed.writeBinding(n.tf.bind, next)
	if dst != nil && n.tf.onChange != nil {
		*dst = append(*dst, postCommitEvent{
			kind:   postCommitTextChange,
			id:     n.id,
			owner:  n.owner,
			dir:    n.ts.layoutDirection,
			th:     w.nodeTheme(n),
			text:   next,
			layer:  n,
			ed:     ed,
			onText: n.tf.onChange,
		})
		return
	}
	if n.tf.onChange != nil {
		n.tf.onChange(w.nodeContext(n), next)
	}
	w.refreshField(n, causeEvent)
	if (ed.text != ed.lastProp || ed.pending.active) && !w.fieldBoundaryDirty(n) {
		w.reconcileEdit(n, ed, ed.lastProp)
	}
}

// commitFieldText replaces field n's text through the unified controlled
// commit pipeline (shared by Agent.SetValue and Combobox acceptance).
func (w *windowRuntime) commitFieldText(n *node, value string, cause renderCause, directComboChange bool, afterChange func(cx *Cx)) {
	if n == nil || n.tf == nil || n.disabled || n.tf.readOnly {
		return
	}
	w.discardFieldPreedit(n)
	v := sanitizeFor(n, value)
	ed := w.fieldEdit(n)
	if ed != nil {
		w.app.resetKillAppend()
		if isEditor(n) {
			w.closeCompletion(n, ed)
		}
		if v != ed.text {
			ed.record(editOther)
			ed.selectAll()
			ed.insert(v)
			ed.finishEdit()
		}
	}
	cx := w.nodeContext(n)
	ed.writeBinding(n.tf.bind, v)
	onChange := n.tf.onChange
	if directComboChange && n.tf.combo != nil {
		onChange = n.tf.combo.onChange
	}
	if onChange != nil {
		onChange(cx, v)
	}
	if afterChange != nil {
		afterChange(cx)
	}
	w.refreshField(n, cause)
	if ed != nil && (ed.text != ed.lastProp || ed.pending.active) && !w.fieldBoundaryDirty(n) {
		w.reconcileEdit(n, ed, ed.lastProp)
	}
}

// refreshField publishes the control's own edit buffer. Fields are lowered
// on every build, so an observed owner can reuse its Render output.
func (w *windowRuntime) refreshField(n *node, cause renderCause) {
	// Both direct and post-commit OnChange callbacks finish here.
	if v := n.tf.bind; v != nil {
		if st := w.states[n.id]; st != nil && st.edit != nil {
			st.edit.binding = editBinding{v, v.source.version}
			w.reconcileEdit(n, st.edit, v.value)
		}
	}
	if isObserved(n.owner) {
		w.markDirty()
		return
	}
	w.invalidateBy(n.owner, cause, n.id)
}

// editBlocks returns the incremental multi-line layout of n's current editing
// text, updating the element-owned paragraph cache in place.
func (w *windowRuntime) editBlocks(n *node, ed *editState) *text.Blocks {
	th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
	b := &builder{w: w, th: th, fonts: w.app.fonts, scale: w.scale, textScale: w.presentedTextScale()}
	blk, _, _ := b.areaBlocks(n, ed, ed.text, w.editorDecorations(n, ed.text), n.layoutContent(w.scale).Width)
	return blk
}

// editParagraph returns the layout of a single-line field's current text: the
// presented frame's paragraph, or a new layout when edits arrived after
// that frame was built (several keystrokes can precede the next frame).
func (w *windowRuntime) editParagraph(n *node, ed *editState) *text.Paragraph {
	if n.para != nil && ed.text == n.value {
		return n.para
	}
	th := w.presented.effectiveTheme(n, w.presented.effectiveRootTheme(w.app.theme))
	b := &builder{w: w, th: th, fonts: w.app.fonts, scale: w.scale, textScale: w.presentedTextScale()}
	if n.tf.secure {
		return b.fieldLayout(n, secureShown(ed.text))
	}
	return b.fieldLayout(n, ed.text)
}

// fieldLayout lays out s as single-line field n draws it: on one line.
func (b *builder) fieldLayout(n *node, s string) *text.Paragraph {
	st, opt := b.textOptions(textStyle{size: n.ts.size, weight: n.ts.weight, family: n.ts.family, layoutDirection: n.ts.layoutDirection, lang: n.ts.lang, fixedTextScale: n.ts.fixedTextScale}, 0)
	opt.Wrap = false
	return b.fonts.Layout(s, st, opt)
}

// fieldShown returns what single-line field n draws for value: one bullet
// per character in a password field, and the placeholder (placeholder
// true) while value is empty. at maps offsets of value to offsets of
// shown.
func fieldShown(n *node, value string) (shown string, at func(int) int, placeholder bool) {
	at = func(i int) int { return i }
	if n.tf.secure && value != "" {
		raw := value
		at = func(i int) int { return secureOffset(raw, i) }
		value = secureShown(raw)
	}
	if value == "" {
		return n.tf.placeholder, at, true
	}
	return value, at, false
}

// fieldPointer places the caret at p.
func (w *windowRuntime) fieldPointer(n *node, p Point, extend bool) {
	w.app.resetKillAppend()
	ed := w.fieldEdit(n)
	if ed == nil || extend && w.staleUnit(n, ed) {
		return
	}
	if isEditor(n) {
		caret, anchor := ed.caret, ed.anchor
		defer func() {
			if ed.caret != caret || ed.anchor != anchor {
				w.closeCompletion(n, ed)
			}
		}()
	}
	p = w.presented.window(n).unmap(p) // to n's space
	if n.tf.multiline {
		w.moveAreaPointer(n, ed, p, extend, n.scroll.Y)
		w.markDirty()
		return
	}
	para := w.editParagraph(n, ed)
	cb, s := n.fieldBox(), w.scale/n.zoom // n's space to paragraph pixels
	if len(para.Lines) == 0 {
		return
	}
	line := &para.Lines[0]
	x := (p.X-cb.X)*s - fieldOrigin(line, cb.Width*s, ed.scrollX)
	i, a := line.IndexAtX(x)
	if n.tf.secure {
		i, a = secureIndex(ed.text, i), text.AffinityStrong // the paragraph holds bullets
	}
	ed.move(i, extend)
	ed.affinity = a
	w.markDirty()
}

// moveAreaPointer places the caret of multi-line field n at p, in n's
// space, with its text scrolled to scrollY (logical px), so an auto-scroll
// step can hit-test the text it has just scrolled in before the next
// placement.
func (w *windowRuntime) moveAreaPointer(n *node, ed *editState, p Point, extend bool, scrollY float32) {
	blk := w.editBlocks(n, ed)
	cb, s := n.fieldBox(), w.scale/n.zoom // n's space to paragraph pixels
	i, a := blk.IndexAt((p.X-cb.X)*s+ed.scrollX, (p.Y-cb.Y)*s+scrollY*w.scale, w.areaShift(n))
	ed.move(i, extend)
	ed.affinity = a
}

// caretLine returns the multi-line Blocks (when multiline), paragraph and line
// index, paragraph start offset, the line holding the caret (nil on the empty
// line after a final newline or in a password field), and its reading direction.
func (w *windowRuntime) caretLine(n *node, ed *editState) (blk *text.Blocks, para, li, start int, line *text.Line, rtl bool) {
	if n.tf.secure {
		return nil, 0, 0, 0, nil, n.ts.layoutDirection == LayoutDirectionRightToLeft
	}
	if n.tf.multiline {
		blk = w.editBlocks(n, ed)
		k, row, virtual := blk.LineOf(ed.caret, ed.affinity)
		if virtual {
			return blk, k, row, len(ed.text), nil, blk.EmptyRightToLeft()
		}
		p, pStart, _ := blk.Paragraph(k)
		l := &p.Lines[row]
		return blk, k, row, pStart, l, l.RightToLeft
	}
	p := w.editParagraph(n, ed)
	if len(p.Lines) == 0 {
		return nil, 0, 0, 0, nil, p.EmptyRightToLeft
	}
	return nil, 0, 0, 0, &p.Lines[0], p.Lines[0].RightToLeft
}

// caretRightToLeft reports whether the caret is on a right-to-left line.
func (w *windowRuntime) caretRightToLeft(n *node, ed *editState) bool {
	_, _, _, _, _, rtl := w.caretLine(n, ed)
	return rtl
}

// arrow moves the caret one grapheme right or left on screen (ADR-018),
// on to the next or previous line of a multi-line field at the edge of a
// line. Without extend a selection collapses to its end on that side in
// the line's direction.
func (w *windowRuntime) arrow(n *node, ed *editState, right, extend bool) {
	blk, k, li, start, l, rtl := w.caretLine(n, ed)
	if l == nil {
		if right != rtl {
			ed.right(extend)
		} else {
			ed.left(extend)
		}
		return
	}
	if ed.hasSelection() && !extend {
		a, b := ed.selRange()
		if right == l.RightToLeft {
			ed.move(a, false)
		} else {
			ed.move(b, false)
		}
		return
	}
	i, a, ok := l.MoveVisual(ed.caret-start, ed.affinity, right)
	if ok {
		i += start
	} else if blk != nil {
		i, a, ok = blk.CrossLine(k, li, right)
	}
	if ok {
		ed.move(i, extend)
		ed.affinity = a
	}
}
