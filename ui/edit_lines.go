package ui

import (
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/text"
)

// editLines retains the identities of the focused editor's hard lines. An ID
// slice is immutable once created, including when an AX client retains it.
type editLines struct {
	ids        []uint64
	next       uint64
	undo, redo [][]lineSplice
}

// A structural edit replaces contiguous line IDs. Unaffected IDs on both
// sides remain in order. Reversing an edit creates fresh IDs for revived lines.
type lineSplice struct{ at, remove, insert int }

func hardBreaks(s string) int {
	n := 0
	var last rune
	for _, r := range s {
		if text.IsLineBreak(r) && !(r == '\n' && last == '\r') {
			n++
		}
		last = r
	}
	return n
}

func (l *editLines) reset(value string) {
	l.ids = l.apply(nil, lineSplice{insert: hardBreaks(value) + 1})
	l.undo, l.redo = nil, nil
}

// changedRange finds the differing byte ranges with shared rune-aligned ends.
func changedRange(old, value string) (start, oldEnd, newEnd int) {
	limit := min(len(old), len(value))
	for start < limit && old[start] == value[start] {
		start++
	}
	for start > 0 && (!runeBoundary(old, start) || !runeBoundary(value, start)) {
		start--
	}
	oldEnd, newEnd = len(old), len(value)
	for oldEnd > start && newEnd > start && old[oldEnd-1] == value[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for !runeBoundary(old, oldEnd) || !runeBoundary(value, newEnd) {
		oldEnd++
		newEnd++
	}
	return start, oldEnd, newEnd
}

func runeBoundary(value string, offset int) bool {
	return offset == len(value) || utf8.RuneStart(value[offset])
}

func (l *editLines) apply(ids []uint64, change lineSplice) []uint64 {
	if change.insert == 0 && change.remove == 0 {
		return ids
	}
	next := make([]uint64, len(ids)-change.remove+change.insert)
	copy(next, ids[:change.at])
	for i := range change.insert {
		l.next++
		next[change.at+i] = l.next
	}
	copy(next[change.at+change.insert:], ids[change.at+change.remove:])
	return next
}

func structuralEdit(value string, start, end int, replacement string, composing bool) lineSplice {
	// An edit next to CR or LF can create or divide a CRLF pair. Include
	// that delimiter in the splice before counting old and new hard breaks.
	lo, hi := start, end
	leftCR := start > 0 && value[start-1] == '\r'
	rightLF := end < len(value) && value[end] == '\n'
	// A nonempty replacement supplies the two new neighbors of the edit.
	startsLF, endsCR := rightLF, leftCR
	if replacement != "" {
		startsLF = replacement[0] == '\n'
		endsCR = replacement[len(replacement)-1] == '\r'
	}
	if leftCR && (startsLF || start < len(value) && value[start] == '\n') {
		lo--
	}
	if rightLF && (endsCR || end > 0 && value[end-1] == '\r') {
		hi++
	}
	before, after := hardBreaks(value[lo:hi]), hardBreaks(value[lo:start]+replacement+value[end:hi])
	if before == 0 && after == 0 || value[start:end] == replacement {
		return lineSplice{}
	}
	row := hardBreaks(value[:lo])
	prev, _ := utf8.DecodeLastRuneInString(value[:lo])
	keepLeft := composing || lo > 0 && !text.IsLineBreak(prev)
	// On ordinary mid-line splits/joins the prefix keeps its identity. At
	// the start of a line the original suffix keeps it instead, including
	// when inserting a duplicate line immediately before it. Marked text
	// stays anchored to the composing line even at its beginning.
	change := lineSplice{row, before, after}
	if keepLeft {
		change.at++
		if before > 0 && after > 0 {
			change.remove--
			change.insert--
		}
	}
	return change
}

func (l *editLines) replace(value string, start, end int, replacement string) {
	change := structuralEdit(value, start, end, replacement, false)
	if change.remove == 0 && change.insert == 0 {
		return
	}
	l.ids = l.apply(l.ids, change)
	if len(l.undo) > 0 {
		i := len(l.undo) - 1
		l.undo[i] = append(l.undo[i], change)
	}
}

func (l *editLines) clone() *editLines {
	if l == nil {
		return nil
	}
	c := &editLines{
		ids:  append([]uint64(nil), l.ids...),
		next: l.next,
	}
	if len(l.undo) > 0 {
		c.undo = make([][]lineSplice, len(l.undo))
		for i, g := range l.undo {
			c.undo[i] = append([]lineSplice(nil), g...)
		}
	}
	if len(l.redo) > 0 {
		c.redo = make([][]lineSplice, len(l.redo))
		for i, g := range l.redo {
			c.redo[i] = append([]lineSplice(nil), g...)
		}
	}
	return c
}

func (l *editLines) recordTracked() (shifted bool, dropped []lineSplice, savedRedo [][]lineSplice) {
	savedRedo = l.redo
	l.redo = nil
	l.undo = append(l.undo, nil)
	if len(l.undo) > maxUndo {
		shifted, dropped = true, l.undo[0]
		l.undo[0] = nil
		l.undo = l.undo[1:]
	}
	return shifted, dropped, savedRedo
}

func (l *editLines) restoreTracked(undo bool, value string) (synthetic bool) {
	from, to := &l.redo, &l.undo
	if undo {
		from, to = &l.undo, &l.redo
	}
	var group []lineSplice
	if n := len(*from); n > 0 {
		group = (*from)[n-1]
		(*from)[n-1] = nil
		*from = (*from)[:n-1]
		for i := range len(group) {
			step := group[i]
			if undo {
				step = group[len(group)-1-i]
				step.remove, step.insert = step.insert, step.remove
			}
			l.ids = l.apply(l.ids, step)
		}
	} else {
		// This history entry predates the first request for stable identities.
		// Its edit location is unknown, in particular among identical lines.
		synthetic = true
		change := lineSplice{0, len(l.ids), hardBreaks(value) + 1}
		l.ids = l.apply(l.ids, change)
		if undo {
			change.remove, change.insert = change.insert, change.remove
		}
		group = []lineSplice{change}
	}
	*to = append(*to, group)
	return synthetic
}
