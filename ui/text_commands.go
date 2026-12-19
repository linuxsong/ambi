package ui

import (
	"math"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// killBuffer holds the app-wide Emacs kill text together with the exact
// window, field, edit epoch, document revision, and window sequence token
// required to append consecutive kill commands.
type killBuffer struct {
	buf       string
	prev      string // snapshot before unconfirmed controlled kills (for rollback)
	pending   bool
	win       *windowRuntime
	fieldID   string
	editEpoch uint64
	textRev   uint64
	seq       uint64
}

func isModifierKey(k KeyName) bool {
	switch strings.ToLower(string(k)) {
	case "shift", "ctrl", "control", "alt", "option", "cmd", "command", "meta", "super", "capslock", "fn":
		return true
	default:
		return false
	}
}

func (w *windowRuntime) bumpKillSeq() {
	if !w.verifying() {
		w.killSeq++
	}
}

func (a *App) canAppendKill(w *windowRuntime, fieldID string, ed *editState) bool {
	return a != nil && w != nil && ed != nil &&
		a.kill.win == w && a.kill.fieldID == fieldID &&
		a.kill.editEpoch == ed.epoch && a.kill.textRev == ed.textRevision &&
		a.kill.seq == w.killSeq
}

func (a *App) matchesPendingKill(w *windowRuntime, fieldID string, ed *editState) bool {
	return a != nil && w != nil && ed != nil && a.kill.pending &&
		a.kill.win == w && a.kill.fieldID == fieldID &&
		a.kill.editEpoch == ed.epoch && a.kill.textRev == ed.textRevision
}

func (a *App) commitPendingKill(w *windowRuntime, fieldID string, ed *editState) {
	if a.matchesPendingKill(w, fieldID, ed) {
		a.kill.prev = ""
		a.kill.pending = false
	}
}

func (a *App) rollbackPendingKill() {
	if a == nil || !a.kill.pending {
		return
	}
	a.kill.buf = a.kill.prev
	a.kill.prev = ""
	a.kill.pending = false
	a.kill.win = nil
}

func (a *App) recordKill(w *windowRuntime, fieldID string, ed *editState, killed string, secure, appendKill bool) {
	if a == nil {
		return
	}
	if secure {
		a.kill.win = nil
		a.kill.prev = ""
		a.kill.pending = false
		return
	}
	prev, pending := "", false
	if ed.pending.active {
		pending = true
		if a.kill.pending && appendKill {
			prev = a.kill.prev
		} else {
			prev = a.kill.buf
		}
	}
	if appendKill {
		a.kill.buf += killed
	} else {
		a.kill.buf = killed
	}
	w.killSeq++
	a.kill = killBuffer{
		buf:       a.kill.buf,
		prev:      prev,
		pending:   pending,
		win:       w,
		fieldID:   fieldID,
		editEpoch: ed.epoch,
		textRev:   ed.textRevision,
		seq:       w.killSeq,
	}
}

// resolveEditCommand returns cmd when provided by the platform, or maps direct
// macOS Emacs keystrokes (for headless tests bypassing Cocoa key bindings).
// Non-macOS targets never remap plain Control shortcuts such as Ctrl-A/K/Y.
func resolveEditCommand(e KeyEvent, cmd platform.EditCommand) platform.EditCommand {
	if cmd != platform.EditCommandNone || !macTextKeys {
		return cmd
	}
	switch e.Mods {
	case ModCtrl:
		switch e.Key {
		case "a":
			return platform.EditCommandParagraphStart
		case "e":
			return platform.EditCommandParagraphEnd
		case "k":
			return platform.EditCommandKillToParagraphEnd
		case "y":
			return platform.EditCommandYank
		case "t":
			return platform.EditCommandTranspose
		case "o":
			return platform.EditCommandOpenLine
		case "l":
			return platform.EditCommandCenterSelection
		case "v":
			return platform.EditCommandPageDownMove
		}
	case ModCtrl | ModShift:
		switch e.Key {
		case "a":
			return platform.EditCommandParagraphStartSelect
		case "e":
			return platform.EditCommandParagraphEndSelect
		case "v":
			return platform.EditCommandPageDownSelect
		}
	default:
		return platform.EditCommandNone
	}
	return platform.EditCommandNone
}

func isEditingCommand(cmd platform.EditCommand) bool {
	switch cmd {
	case platform.EditCommandKillToParagraphEnd,
		platform.EditCommandYank,
		platform.EditCommandTranspose,
		platform.EditCommandOpenLine:
		return true
	default:
		return false
	}
}

// paragraphBounds returns the byte range [start, end) of the hard paragraph
// (delimited by LF or CRLF) containing pos, without its trailing line break.
func paragraphBounds(s string, pos int) (start, end int) {
	pos = max(0, min(len(s), pos))
	if pos > 0 && pos < len(s) && s[pos-1] == '\r' && s[pos] == '\n' {
		pos--
	}
	if nl := strings.LastIndexByte(s[:pos], '\n'); nl >= 0 {
		start = nl + 1
	}
	end = len(s)
	if nl := strings.IndexByte(s[pos:], '\n'); nl >= 0 {
		end = pos + nl
		if end > start && s[end-1] == '\r' {
			end--
		}
	}
	return start, end
}

// selectedLineBlock returns the byte range covering the lines touched by [a, b).
// When b lands at column 0 immediately after a newline, that trailing line is excluded.
func selectedLineBlock(s string, a, b int) (blockStart, blockEnd int) {
	blockStart, _ = paragraphBounds(s, a)
	endPos := b
	if b > a && s[b-1] == '\n' {
		endPos = b - 1
	}
	_, blockEnd = paragraphBounds(s, endPos)
	return blockStart, blockEnd
}

func indentSelection(ed *editState) {
	if !ed.hasSelection() {
		ed.record(editOther)
		ed.insert("\t")
		return
	}
	a, b := ed.selRange()
	if strings.IndexByte(ed.text[a:b], '\n') < 0 {
		ed.record(editOther)
		ed.insert("\t")
		return
	}
	blockStart, blockEnd := selectedLineBlock(ed.text, a, b)
	block := ed.text[blockStart:blockEnd]
	var out strings.Builder
	out.Grow(len(block) + strings.Count(block, "\n") + 1)
	added := 0
	for pos := 0; pos <= len(block); {
		out.WriteByte('\t')
		added++
		nl := strings.IndexByte(block[pos:], '\n')
		if nl < 0 {
			out.WriteString(block[pos:])
			break
		}
		out.WriteString(block[pos : pos+nl+1])
		pos += nl + 1
	}
	forward := ed.caret >= ed.anchor
	newA, newB := a, b+added
	if a > blockStart {
		newA++
	}
	ed.record(editOther)
	ed.replace(blockStart, blockEnd, out.String())
	if forward {
		ed.anchor, ed.caret = newA, newB
	} else {
		ed.anchor, ed.caret = newB, newA
	}
	ed.affinity, ed.hasGoalX = text.AffinityStrong, false
}

func unindentSelection(ed *editState) bool {
	a, b := ed.selRange()
	blockStart, blockEnd := selectedLineBlock(ed.text, a, b)
	block := ed.text[blockStart:blockEnd]
	var out strings.Builder
	out.Grow(len(block))
	removed, removedBeforeA, removedBeforeB := 0, 0, 0
	for pos := 0; pos <= len(block); {
		lineStart := blockStart + pos
		if pos < len(block) && block[pos] == '\t' {
			pos++
			removed++
			if lineStart < a {
				removedBeforeA++
			}
			if lineStart < b {
				removedBeforeB++
			}
		}
		nl := strings.IndexByte(block[pos:], '\n')
		if nl < 0 {
			out.WriteString(block[pos:])
			break
		}
		out.WriteString(block[pos : pos+nl+1])
		pos += nl + 1
	}
	if removed == 0 {
		return false
	}
	forward := ed.caret >= ed.anchor
	newA, newB := max(blockStart, a-removedBeforeA), max(blockStart, b-removedBeforeB)
	ed.record(editOther)
	ed.replace(blockStart, blockEnd, out.String())
	if forward {
		ed.anchor, ed.caret = newA, newB
	} else {
		ed.anchor, ed.caret = newB, newA
	}
	ed.affinity, ed.hasGoalX = text.AffinityStrong, false
	return true
}

func (w *windowRuntime) applyEditCommand(n *node, ed *editState, cmd platform.EditCommand) bool {
	switch cmd {
	case platform.EditCommandParagraphStart, platform.EditCommandParagraphStartSelect:
		start, _ := paragraphBounds(ed.text, ed.caret)
		ed.move(start, cmd == platform.EditCommandParagraphStartSelect)
		w.revealCaretAndMark(n, ed)
		return true
	case platform.EditCommandParagraphEnd, platform.EditCommandParagraphEndSelect:
		_, end := paragraphBounds(ed.text, ed.caret)
		ed.moveEnd(end, cmd == platform.EditCommandParagraphEndSelect)
		w.revealCaretAndMark(n, ed)
		return true
	case platform.EditCommandKillToParagraphEnd:
		w.killToParagraphEnd(n, ed)
		return true
	case platform.EditCommandYank:
		w.yankKillBuffer(n, ed)
		return true
	case platform.EditCommandTranspose:
		w.transposeGraphemes(n, ed)
		return true
	case platform.EditCommandOpenLine:
		return w.openLineInArea(n, ed)
	case platform.EditCommandCenterSelection:
		if !n.tf.multiline {
			return false
		}
		w.requestAreaCaretCenter(n, ed)
		return true
	case platform.EditCommandPageUpMove, platform.EditCommandPageUpSelect:
		if !n.tf.multiline {
			return false
		}
		w.verticalMove(n, ed, -1, cmd == platform.EditCommandPageUpSelect, true)
		return true
	case platform.EditCommandPageDownMove, platform.EditCommandPageDownSelect:
		if !n.tf.multiline {
			return false
		}
		w.verticalMove(n, ed, 1, cmd == platform.EditCommandPageDownSelect, true)
		return true
	default:
		return false
	}
}

func (w *windowRuntime) revealCaretAndMark(n *node, ed *editState) {
	w.requestAreaCaret(n, ed, 0)
	w.markDirty()
}

func (w *windowRuntime) killToParagraphEnd(n *node, ed *editState) {
	start, end := ed.selRange()
	if !ed.hasSelection() {
		if ed.caret >= len(ed.text) {
			return
		}
		_, paraEnd := paragraphBounds(ed.text, ed.caret)
		if ed.caret < paraEnd {
			start, end = ed.caret, paraEnd
		} else if strings.HasPrefix(ed.text[ed.caret:], "\r\n") {
			start, end = ed.caret, ed.caret+2
		} else if ed.text[ed.caret] == '\n' {
			start, end = ed.caret, ed.caret+1
		} else {
			return
		}
	}
	killed := ed.text[start:end]
	appendKill := w.app.canAppendKill(w, n.id, ed)
	ed.record(editDeleting)
	ed.replace(start, end, "")
	revAfter := ed.textRevision
	w.fieldChanged(n, ed)
	if ed.textRevision == revAfter {
		w.app.recordKill(w, n.id, ed, killed, n.tf.secure, appendKill)
	}
}

func (w *windowRuntime) yankKillBuffer(n *node, ed *editState) {
	if w.app == nil || w.app.kill.buf == "" {
		return
	}
	s := sanitizeFor(n, w.app.kill.buf)
	if ed.selected() == s {
		return
	}
	ed.record(editOther)
	ed.insert(s)
	w.fieldChanged(n, ed)
}

// transposeRange locates the two adjacent grapheme clusters [b0, b1) and
// [b1, b2) within [paraStart, paraEnd) to swap using O(1) windowed helpers.
func transposeRange(s string, caret, paraStart, paraEnd int) (b0, b1, b2 int, ok bool) {
	if caret <= paraStart || paraEnd-paraStart < 2 {
		return 0, 0, 0, false
	}
	if caret >= paraEnd {
		b2 = paraEnd
		b1 = text.PrevGrapheme(s, b2)
		b0 = text.PrevGrapheme(s, b1)
	} else {
		b0 = text.PrevGrapheme(s, caret)
		b1 = caret
		b2 = text.NextGrapheme(s, caret)
	}
	if b0 < paraStart || b2 > paraEnd || b0 >= b1 || b1 >= b2 {
		return 0, 0, 0, false
	}
	return b0, b1, b2, true
}

func (w *windowRuntime) transposeGraphemes(n *node, ed *editState) {
	if ed.hasSelection() {
		return
	}
	paraStart, paraEnd := paragraphBounds(ed.text, ed.caret)
	b0, b1, b2, ok := transposeRange(ed.text, ed.caret, paraStart, paraEnd)
	if !ok {
		return
	}
	first, second := ed.text[b0:b1], ed.text[b1:b2]
	if first == second {
		ed.move(b2, false)
		w.revealCaretAndMark(n, ed)
		return
	}
	ed.record(editOther)
	ed.replace(b0, b2, second+first)
	ed.affinity = text.AffinityStrong
	w.fieldChanged(n, ed)
}

func (w *windowRuntime) openLineInArea(n *node, ed *editState) bool {
	if !n.tf.multiline {
		return false
	}
	a, b := ed.selRange()
	ed.record(editOther)
	ed.replace(a, b, "\n")
	caret := a
	if caret > 0 && ed.text[caret-1] == '\r' {
		caret--
	}
	ed.caret, ed.anchor, ed.affinity, ed.hasGoalX = caret, caret, text.AffinityStrong, false
	w.fieldChanged(n, ed)
	return true
}

// verticalMove steps the caret by a line or viewport page while preserving the
// horizontal goal column (stored in logical px) across consecutive vertical moves.
func (w *windowRuntime) verticalMove(n *node, ed *editState, dir int, extend, page bool) {
	blk := w.editBlocks(n, ed)
	shift := w.areaShift(n)
	scale := w.scale
	if !(scale > 0) {
		scale = 1
	}
	goalLogical := ed.goalX
	var goalPhys float32
	if !ed.hasGoalX {
		goalPhys, _ = blk.Caret(ed.caret, ed.affinity, shift)
		goalLogical = goalPhys / scale
	} else {
		goalPhys = goalLogical * scale
	}
	var pageDelta float32
	if page && blk.LineHeight() > 0 {
		size := w.scrollPage(n)
		pageDelta = float32(dir) * size
		dir *= max(1, int(math.Round(float64(size*scale/blk.LineHeight()))))
	}
	i, a := blk.VerticalAt(ed.caret, ed.affinity, dir, goalPhys, shift)
	ed.move(i, extend)
	ed.affinity = a
	ed.goalX, ed.hasGoalX = goalLogical, true
	w.requestAreaCaret(n, ed, pageDelta)
	w.markDirty()
}
