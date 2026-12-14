package accesskit

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	maxRunCharacters = 255
	passwordBullet   = "•"
)

type textRun struct {
	lengths, words    []uint8
	positions, widths []float32
	rightToLeft       bool
	previous, next    uint64
}

type textPosition struct {
	node  uint64
	index uintptr
}

type textSelection struct {
	anchor, focus textPosition
}

type textSegment struct {
	node       node
	start, end int // source bytes relative to the line
	// Password runs publish one bullet per grapheme; decoding a position
	// uses these original grapheme lengths instead of the bullet lengths.
	original []int
}

func (s textSegment) lengthAt(i int) int {
	if s.original != nil {
		return s.original[i]
	}
	return int(s.node.text.lengths[i])
}

type visualLineKey struct {
	id   uint64
	wrap int
}

type mappedLine struct {
	key     visualLineKey
	visited uint64
	source  platform.TextLine
	bounds  rect
	runs    []textSegment
}

type editorState struct {
	field       uint64
	secure      bool
	interactive bool
	text        string
	source      *platform.TextLineSource
	clip        rect
	lines       []*mappedLine
	byLine      map[visualLineKey]*mappedLine
	revision    uint64
	children    []uint64
	selection   *textSelection
	// The byte offsets last published, kept through a character drag.
	anchor, caret int
}

func (m *mapper) updateEditor(text platform.AccessibleText, entry *entry, update *treeUpdate) {
	m.updateText(&m.editor, text, entry, true, update)
}

func (m *mapper) updateText(e *editorState, text platform.AccessibleText, entry *entry, interactive bool, update *treeUpdate) {
	beforeRuns := len(update.nodes)
	oldField, oldChildren, oldSelection, oldText := e.field, e.children, e.selection, e.text
	oldInteractive := e.interactive
	var rebuild bool
	if text.ID == "" || text.ID != entry.source.ID || !hasFieldText(entry.source) {
		*e = editorState{}
	} else {
		if e.field != entry.node.id || e.secure != entry.source.Secure {
			*e = editorState{field: entry.node.id, secure: entry.source.Secure}
		}
		// A shared immutable line source can be reused for a selection-only
		// update. The field's ancestor clip is computed independently.
		var clip rect
		if interactive {
			clip = entry.node.bounds
		}
		e.interactive = interactive
		rebuild = text.Source == nil || e.source != text.Source || e.text != text.Text || e.clip != clip || oldInteractive != interactive
		if oldInteractive != interactive && e.field == oldField && e.text == text.Text {
			e.rekeyLines(text)
		}
		if rebuild && !m.buildRuns(e, text, clip, update) {
			// Inconsistent offsets would send AccessKit an invalid UTF-8
			// range. Leave the semantic field available without text runs.
			update.nodes = update.nodes[:beforeRuns]
			*e = editorState{}
		}
	}
	if oldField != 0 && oldField != e.field {
		if stillPresent := m.byID[oldField]; stillPresent != nil {
			update.setMappedNode(stillPresent.node, beforeRuns, true)
		}
	}
	if e.field == 0 {
		return
	}
	oldAnchor, oldCaret := e.anchor, e.caret
	if !text.Selecting {
		e.anchor, e.caret = text.Anchor, text.Caret
	}
	if text.Anchor == -1 && text.Caret == -1 {
		e.selection = nil
	} else if (!text.Selecting || e.selection != nil) &&
		(rebuild || e.selection == nil || oldAnchor != e.anchor || oldCaret != e.caret) {
		s := textSelection{e.position(e.anchor), e.position(e.caret)}
		if e.selection == nil || *e.selection != s {
			e.selection = &s
		}
	}
	changed := oldField != e.field || oldInteractive != interactive || (!e.secure && oldText != e.text) ||
		!sameOptional(oldSelection, e.selection) || !sameSlice(oldChildren, e.children)
	if !changed && !slices.ContainsFunc(update.nodes[:beforeRuns], func(n node) bool { return n.id == e.field }) {
		return
	}
	n := entry.node
	// AccessKit reads an explicit field value before consulting text runs.
	// Keep both views on the same document, including uncommitted IME text.
	if !e.secure {
		n.value, n.hasEditorValue = e.text, true
	}
	if len(n.children) == 0 {
		n.children = e.children
	} else {
		n.children = append(slices.Clone(n.children), e.children...)
	}
	n.selection = e.selection
	if interactive && !n.disabled && !n.readOnly {
		n.actions = append(slices.Clone(n.actions), actionSetTextSelection, actionReplaceSelectedText)
		if !entry.source.Secure {
			n.actions = append(n.actions, actionSetValue)
		}
	}
	update.setMappedNode(n, beforeRuns, changed)
}

// Immutable snapshots share the backing arrays of unchanged lines.
func sameSlice[T comparable](a, b []T) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0] || slices.Equal(a, b))
}

// setMappedNode replaces the change already collected for n, or appends
// n when changed. A TreeUpdate must contain each changed ID only once.
func (u *treeUpdate) setMappedNode(n node, beforeRuns int, changed bool) {
	for i := range u.nodes[:beforeRuns] {
		if u.nodes[i].id == n.id {
			u.nodes[i] = n
			return
		}
	}
	if changed {
		u.nodes = append(u.nodes, n)
	}
}

func textLineKey(line platform.TextLine, index int) visualLineKey {
	if line.ID == 0 {
		return visualLineKey{wrap: index}
	}
	return visualLineKey{line.ID, line.WrapIndex}
}

// Unfocused layout can use visual indices before the editor has hard-line
// IDs. Carry its runs into the focused layout when the byte ranges agree.
func (e *editorState) rekeyLines(text platform.AccessibleText) {
	clear(e.byLine)
	for i := range min(len(e.lines), text.LineCount()) {
		old, line := e.lines[i], text.Line(i)
		key := textLineKey(line, i)
		if old != nil && old.source.Start == line.Start && old.source.End == line.End && e.byLine[key] == nil {
			old.key, e.byLine[key] = key, old
		} else {
			e.lines[i] = nil
		}
	}
}

func (m *mapper) buildRuns(e *editorState, text platform.AccessibleText, clip rect, update *treeUpdate) bool {
	count := text.LineCount()
	// The empty last visual line after a hard break has no run. AccessKit
	// cannot traverse an empty run after a newline (#836).
	for count > 1 {
		last := text.Line(count - 1)
		if last.Start != len(text.Text) || last.End != len(text.Text) {
			break
		}
		count--
	}
	if count == 0 && text.Text != "" {
		return false
	}
	lineCount := max(1, count) // the empty document still needs a caret
	var offset, childCount int
	if e.byLine == nil {
		e.byLine = make(map[visualLineKey]*mappedLine, lineCount)
	}
	e.revision++
	idsChanged := lineCount != len(e.lines)
	e.lines = slices.Grow(e.lines, max(0, lineCount-len(e.lines)))
	if lineCount < len(e.lines) {
		clear(e.lines[lineCount:])
	}
	e.lines = e.lines[:lineCount]
	for i := range lineCount {
		var l platform.TextLine
		if count > 0 {
			l = text.Line(i)
		}
		if l.Start != offset || l.End < l.Start || l.End > len(text.Text) ||
			(l.Start == l.End && text.Text != "") || (l.End < len(text.Text) && !utf8.RuneStart(text.Text[l.End])) {
			return false
		}
		key := textLineKey(l, i)
		line := e.lines[i]
		if line == nil || line.key != key {
			line = e.byLine[key]
			if line == nil {
				line = &mappedLine{key: key}
				e.byLine[key] = line
			}
			e.lines[i] = line
			idsChanged = true
		}
		if line.visited == e.revision || l.WrapIndex < 0 {
			return false
		}
		line.visited = e.revision
		b := bounds(l.X, l.Y, l.Width, l.Height).clipped(clip)
		if b.top == b.bottom {
			// Keep the scroll-edge anchor. A line outside the viewport
			// has no visible width, even when font shaping changes it.
			b.right = b.left
		}
		was := line.source
		value := text.Text[l.Start:l.End]
		if len(line.runs) == 0 || line.bounds != b || e.text[was.Start:was.End] != value ||
			!sameLine(was, l) {
			if !utf8.ValidString(value) {
				return false
			}
			runs, ok := m.splitLine(l, value, b, e.secure, line.runs, update)
			if !ok {
				return false
			}
			idsChanged = idsChanged || len(line.runs) != len(runs)
			line.runs, line.bounds = runs, b
		}
		line.source = l
		offset = l.End
		childCount += len(line.runs)
	}
	if offset != len(text.Text) {
		return false
	}
	if idsChanged {
		for key, line := range e.byLine {
			if line.visited != e.revision {
				delete(e.byLine, key)
			}
		}
		children := make([]uint64, 0, childCount)
		for _, line := range e.lines {
			for _, run := range line.runs {
				children = append(children, run.node.id)
			}
		}
		e.children = children
	}
	e.text, e.source, e.clip = text.Text, text.Source, clip
	return true
}

func sameLine(a, b platform.TextLine) bool {
	return a.RightToLeft == b.RightToLeft && sameSlice(a.Clusters, b.Clusters) &&
		sameSlice(a.WordStarts, b.WordStarts) && sameSlice(a.ClusterX, b.ClusterX) &&
		sameSlice(a.ClusterWidth, b.ClusterWidth)
}

type character struct {
	end         int
	wordStart   bool
	left, right float64
}

func (m *mapper) splitLine(line platform.TextLine, value string, b rect, secure bool, old []textSegment, update *treeUpdate) ([]textSegment, bool) {
	var runs []textSegment
	var buffer [maxRunCharacters]character
	chars := buffer[:0]
	hasPositions := len(line.ClusterX) == len(line.Clusters) && len(line.ClusterWidth) == len(line.Clusters) && b.left < b.right && b.top < b.bottom
	start, offset, word := 0, 0, 0
	for i, size := range line.Clusters {
		if size <= 0 || size > len(value)-offset {
			return nil, false
		}
		end := offset + size
		if end < len(value) && !utf8.RuneStart(value[end]) {
			return nil, false
		}
		c := character{}
		if word < len(line.WordStarts) && line.WordStarts[word] == i {
			c.wordStart = true
			word++
		}
		if hasPositions {
			c.left = float64(line.ClusterX[i])
			c.right = c.left + float64(line.ClusterWidth[i])
		}
		for offset < end {
			c.end = end
			if !secure && end-offset > 255 {
				c.end = offset + 255
				for !utf8.RuneStart(value[c.end]) {
					c.end--
				}
			}
			chars = append(chars, c)
			offset = c.end
			c.wordStart = false // only the first piece of an oversized grapheme
			if len(chars) == maxRunCharacters {
				runs = append(runs, makeSegment(chars, value, start, offset, b, line.RightToLeft, hasPositions, secure))
				chars = chars[:0]
				start = offset
			}
		}
	}
	if offset != len(value) {
		return nil, false
	}
	if len(chars) != 0 || len(runs) == 0 {
		runs = append(runs, makeSegment(chars, value, start, offset, b, line.RightToLeft, hasPositions, secure))
	}
	for i := range runs {
		if i < len(old) {
			runs[i].node.id = old[i].node.id
		} else {
			runs[i].node.id = m.allocate()
		}
	}
	for i, run := range runs {
		if i > 0 {
			run.node.text.previous = runs[i-1].node.id
		}
		if i+1 < len(runs) {
			run.node.text.next = runs[i+1].node.id
		}
		if i >= len(old) || !sameRun(run.node, old[i].node) {
			update.nodes = append(update.nodes, run.node)
		}
	}
	return runs, true
}

func makeSegment(chars []character, value string, start, end int, b rect, rtl, geometry, secure bool) textSegment {
	run := &textRun{rightToLeft: rtl, lengths: make([]uint8, len(chars))}
	s := textSegment{
		start: start, end: end,
		node: node{role: roleTextRun, bounds: b, text: run},
	}
	if secure {
		s.node.value = strings.Repeat(passwordBullet, len(chars))
		s.original = make([]int, len(chars))
	} else {
		// Cached lines can survive many edits. A substring of an old
		// document would keep that entire document alive.
		s.node.value = strings.Clone(value[start:end])
	}
	previous := start
	for i, c := range chars {
		size := c.end - previous
		if secure {
			s.original[i], size = size, len(passwordBullet)
		}
		run.lengths[i] = uint8(size)
		if c.wordStart {
			run.words = append(run.words, uint8(i))
		}
		previous = c.end
	}
	if geometry && len(chars) > 0 {
		left, right := chars[0].left, chars[0].right
		for _, c := range chars[1:] {
			left, right = min(left, c.left), max(right, c.right)
		}
		r := (rect{left, b.top, right, b.bottom}).clipped(b)
		s.node.bounds = r
		run.positions = make([]float32, len(chars))
		run.widths = make([]float32, len(chars))
		for i, c := range chars {
			x0, x1 := min(r.right, max(r.left, c.left)), min(r.right, max(r.left, c.right))
			position := x0 - r.left
			if rtl {
				position = r.right - x1
			}
			run.positions[i], run.widths[i] = float32(position), float32(x1-x0)
		}
	}
	return s
}

func sameRun(a, b node) bool {
	x, y := a.text, b.text
	return a.value == b.value && a.bounds == b.bounds && x.rightToLeft == y.rightToLeft &&
		x.previous == y.previous && x.next == y.next &&
		slices.Equal(x.lengths, y.lengths) && slices.Equal(x.words, y.words) &&
		slices.Equal(x.positions, y.positions) && slices.Equal(x.widths, y.widths)
}

func (e *editorState) position(offset int) textPosition {
	offset = min(len(e.text), max(0, offset))
	// At a visual line boundary, point at the next line (if there is one).
	// At a split within a line, keep the position at the end of its run.
	i := sort.Search(len(e.lines), func(i int) bool { return e.lines[i].source.End > offset })
	line := e.lines[min(i, len(e.lines)-1)]
	inLine := offset - line.source.Start
	for _, s := range line.runs {
		if inLine > s.end {
			continue
		}
		p, k := s.start, 0
		for k < len(s.node.text.lengths) {
			next := p + s.lengthAt(k)
			if next > inLine {
				break
			}
			p, k = next, k+1
		}
		return textPosition{s.node.id, uintptr(k)}
	}
	return textPosition{}
}

func (e *editorState) offset(p textPosition) (int, bool) {
	for _, line := range e.lines {
		for _, s := range line.runs {
			if s.node.id != p.node {
				continue
			}
			return s.offset(line.source.Start+s.start, p.index)
		}
	}
	return 0, false
}

func (s *textSegment) offset(start int, index uintptr) (int, bool) {
	if index > uintptr(len(s.node.text.lengths)) {
		return 0, false
	}
	for i := range int(index) {
		start += s.lengthAt(i)
	}
	return start, true
}
