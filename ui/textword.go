package ui

import "github.com/linuxsong/ambi/internal/text"

// wordStart returns the start of the word before byte offset i, skipping
// any non-word segments in between.
func wordStart(s string, i int) int {
	return text.PrevWordStart(s, i)
}

// wordEnd returns the end of the word after byte offset i, skipping any
// non-word segments in between.
func wordEnd(s string, i int) int {
	return text.NextWordEnd(s, i)
}

// moveWord moves the caret to the previous word start or next word end;
// a password field is one word.
func (e *editState) moveWord(forward, extend, secure bool) {
	switch {
	case secure && forward:
		e.move(len(e.text), extend)
	case secure:
		e.move(0, extend)
	case forward:
		e.move(wordEnd(e.text, e.caret), extend)
	default:
		e.move(wordStart(e.text, e.caret), extend)
	}
}

// deleteWord deletes the selection, or from the caret to the previous word
// start or the next word end.
func (e *editState) deleteWord(forward, secure bool) {
	if !e.hasSelection() {
		e.moveWord(forward, true, secure)
	}
	e.insert("")
}

// selectWord selects the word at the caret, or the character there when
// it is not part of a word.
func (e *editState) selectWord() {
	s := e.text
	a, b, ok := text.WordAround(s, e.caret)
	if !ok && b < len(s) {
		b = text.NextGrapheme(s, b)
	}
	e.anchor, e.caret, e.affinity = a, b, text.AffinityStrong
	e.hasGoalX = false
	e.lastKind = editNone
	e.touch()
}

// wordAround returns the word on either side of byte offset i of s.
func wordAround(s string, i int) (int, int) {
	a, b, _ := text.WordAround(s, i)
	return a, b
}

// selectParagraph selects the paragraph at the caret with its separator,
// like NSTextView's triple click.
func (e *editState) selectParagraph() {
	e.anchor, e.caret = text.ParagraphAround(e.text, e.caret)
	e.affinity = text.AffinityStrong
	e.hasGoalX = false
	e.lastKind = editNone
	e.touch()
}

// selectClicks selects for a press clicks clicks long in a field, with the
// caret where it pressed: a double click selects the word, a triple click
// the paragraph of a multi-line field or all of a single-line one, as in
// NSTextView and browsers. A password field is one word, as for moveWord
// and in Chromium's text fields, so a double click selects all of it
// (NSSecureTextField selects a word of the hidden text instead, D1363).
// It returns the unit the press selects by while it is held.
func (e *editState) selectClicks(clicks int, multiline, secure bool) selectUnit {
	switch {
	case clicks == 2 && !secure:
		e.selectWord()
	case clicks >= 3 && multiline:
		e.selectParagraph()
	default:
		e.selectAll()
	}
	a, b := e.selRange()
	return selectUnit{paragraph: clicks >= 3 || secure, start: a, end: b, epoch: e.epoch, rev: e.diff.rev}
}

// selectUnit is what a double or triple press held in a field extends its
// selection by: the words or the paragraphs the pointer goes over, from
// the unit [start, end) the press selected, as in NSTextView, Qt and
// Chromium (D1361). A press that selected all of a field keeps all of it.
type selectUnit struct {
	token      gestureToken
	id         string // the pressed field; "" while a press selects characters
	paragraph  bool   // by paragraphs, not words
	start, end int
	epoch, rev uint64 // editor instance and document revision at the press
}

func (u selectUnit) matches(e *editState) bool {
	return e != nil && u.epoch == e.epoch && u.rev == e.diff.rev
}

// Keep the stale press until release so a later move cannot fall back to
// character selection in the new document.
func (w *windowRuntime) staleUnit(n *node, ed *editState) bool {
	return w.interact.matchesSelectUnit(n.id) && !w.interact.selectUnit.matches(ed)
}

// extendUnit extends the selection u made to the word or paragraph of the
// character the pointer went past to reach byte offset i (the one before i
// past u's end, the one at i before its start), keeping u's own unit.
func (e *editState) extendUnit(u selectUnit, i int) {
	if !u.matches(e) {
		return
	}
	switch {
	case i > u.end:
		_, b := u.around(e.text, text.PrevGrapheme(e.text, i))
		e.anchor, e.caret = u.start, b
	case i < u.start:
		a, _ := u.around(e.text, i)
		e.anchor, e.caret = u.end, a
	default:
		e.anchor, e.caret = u.start, u.end
	}
	e.affinity = text.AffinityStrong
	e.hasGoalX = false
	e.lastKind = editNone
	e.touch()
}

// around returns the paragraph, with its separator, or the word that
// holds the character at byte offset c of s; a character outside words is
// a unit of its own, as for selectWord.
func (u selectUnit) around(s string, c int) (int, int) {
	if u.paragraph {
		return text.ParagraphAround(s, c)
	}
	a, b, ok := text.WordAt(s, c)
	if !ok {
		return c, text.NextGrapheme(s, c)
	}
	return a, b
}
