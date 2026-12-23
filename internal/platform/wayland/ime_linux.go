//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"log/slog"
	"math"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	imeChangeInputMethod = 0
	imeChangeOther       = 1
	maxSurroundingBytes  = 4000
)

type seatTextInput struct {
	textInputProxy uintptr
	textWindow     *window
	field          string
	commits        uint32
	enabledAt      uint32
	waitForDone    bool
	cause          uint32
	sent           textInputSnapshot
	batch          textInputBatch
}

type surroundingText struct {
	text           string
	cursor, anchor int
	valid          bool
}

type textInputSnapshot struct {
	surround surroundingText
	rect     [4]int32
	hint     uint32
}

type textInputBatch struct {
	preedit, commit string
	caret           int32
	before, after   uint32
}

func (s *inputSeat) bindTextInput() {
	if s.p.textInputManager == 0 || s.textInputProxy != 0 {
		return
	}
	s.textInputProxy = s.p.create(s.p.textInputManager, 1, "zwp_text_input_v3", 0, s.proxy)
	s.p.listen(s.textInputProxy, s.textInputEvent)
}

func (w *window) SetTextInput(value *platform.TextInput) {
	w.textInput = value
	if w.closed || w.p == nil || w.p.input == nil {
		return
	}
	for _, s := range w.p.input.seats {
		if w.closed {
			return
		}
		if s.textWindow == w {
			s.syncTextInput()
		}
	}
}

func (s *inputSeat) textInputEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // enter
		if len(a) < 1 {
			return
		}
		if s.p != nil {
			if next := s.p.windows[a[0]]; next != nil && !next.closed && next == s.textWindow && next.retiringInput {
				return
			}
		}
		prev := s.textWindow
		s.textWindow = nil
		s.resetTextInputForWindow(prev, false, false)
		if s.textInputProxy == 0 || s.p == nil {
			return
		}
		next := s.p.windows[a[0]]
		if next == nil || next.closed || next.retiringInput {
			return
		}
		s.textWindow = next
		s.syncTextInput()
	case 1: // leave
		if len(a) < 1 {
			return
		}
		if s.textWindow != nil && a[0] != 0 && s.textWindow.surface == a[0] {
			prev := s.textWindow
			s.textWindow = nil
			s.resetTextInputForWindow(prev, false, false)
		}
	case 2: // preedit_string
		if len(a) < 2 {
			return
		}
		s.batch.preedit, s.batch.caret = nativeString(a[0]), int32(a[1])
	case 3: // commit_string
		if len(a) < 1 {
			return
		}
		s.batch.commit = nativeString(a[0])
	case 4: // delete_surrounding_text
		if len(a) < 2 {
			return
		}
		s.batch.before, s.batch.after = uint32(a[0]), uint32(a[1])
	case 5: // done
		if len(a) < 1 {
			return
		}
		s.applyTextInput(uint32(a[0]))
	}
}

// The runtime's text queries see its current focus before the next
// SetTextInput call. The existing text provider can verify that identity.
func (s *inputSeat) matchesTextField(w *window, field string, allowHidden bool) bool {
	if field == "" || w == nil || w.closed || (!allowHidden && w.hidden) || w.handler == nil {
		return false
	}
	if allowHidden {
		// hideSurface marks w.hidden = true before clearing the final preedit,
		// so production TextInputFocusHandler.TextInputFocused returns false.
		// Verify against the window's active text-input binding instead.
		return w.textInput != nil && w.textInput.ID == field
	}
	if focus, ok := w.handler.(platform.TextInputFocusHandler); ok {
		return focus.TextInputFocused(field)
	}
	if w.textInput != nil && w.textInput.ID == field && w.hasWebHost(field) {
		return true
	}
	if text, ok := w.handler.(platform.TextLinesHandler); ok {
		_, found := text.TextLines(field)
		return found
	}
	return true
}

func (s *inputSeat) currentTextField() bool {
	return s.matchesTextField(s.textWindow, s.field, false)
}

func (s *inputSeat) resetTextInput(disable bool) {
	s.resetTextInputForWindow(s.textWindow, disable, false)
}

// resetTextInputOnHide disables active text input when a window is hiding:
// w.hidden is already true so reentrant SetTextInput cannot re-enable it, while
// one final Preedit("", 0) is still dispatched to clear any active composition.
func (s *inputSeat) resetTextInputOnHide() {
	s.resetTextInputForWindow(s.textWindow, true, true)
}

func (s *inputSeat) resetTextInputForWindow(w *window, disable, allowHidden bool) {
	prevField := s.field
	// Clear internal state before protocol disable and synchronous Preedit
	// dispatch so reentrant SetTextInput/Close never observes stale state or
	// gets overwritten when Preedit returns.
	s.field, s.batch, s.sent = "", textInputBatch{}, textInputSnapshot{}
	s.waitForDone = false
	s.cause = imeChangeOther
	if prevField == "" {
		return
	}
	if disable && s.textInputProxy != 0 && s.p != nil && !s.p.skipNativeCleanup() {
		s.p.send(s.textInputProxy, 2)
		s.commitTextInput("disable")
	}
	if s.matchesTextField(w, prevField, allowHidden) {
		w.handler.Preedit("", 0)
	}
}

func (s *inputSeat) commitTextInput(reason string) {
	s.p.send(s.textInputProxy, 7)
	s.commits++
	if s.p.imeTrace {
		slog.Info("Wayland text-input commit", "serial", s.commits, "reason", reason)
	}
}

func (s *inputSeat) canSyncTextInput(w *window, value *platform.TextInput) bool {
	if w == nil || value == nil || value.Secure || w.closed || w.hidden || w.handler == nil {
		return false
	}
	if s.textWindow != w || s.textInputProxy == 0 || s.waitForDone {
		return false
	}
	if s.p != nil && s.p.skipNativeCleanup() {
		return false
	}
	cur := w.textInput
	return cur != nil && !cur.Secure && cur.ID == value.ID
}

func (s *inputSeat) syncTextInput() {
	w := s.textWindow
	if w == nil || s.textInputProxy == 0 {
		return
	}
	value := w.textInput
	if value == nil || value.Secure || w.closed || w.hidden {
		s.resetTextInput(true)
		return
	}
	if s.field != "" && s.field != value.ID {
		s.resetTextInput(true)
		if !s.canSyncTextInput(w, value) {
			return
		}
	}
	if !s.canSyncTextInput(w, value) {
		return
	}
	value = w.textInput
	enable := s.field == ""
	commitsBefore := s.commits
	next := textSnapshot(w, value)
	// Re-verify liveness, binding, and field generation after synchronous
	// handler queries before sending enable/update + commit.
	if !s.canSyncTextInput(w, value) || s.commits != commitsBefore {
		return
	}
	if (enable && s.field != "") || (!enable && s.field != value.ID) {
		return
	}
	s.sendTextInput(next, enable, s.cause)
	if enable {
		s.field = value.ID
		s.enabledAt = s.commits
	}
}

func textSnapshot(w *window, value *platform.TextInput) textInputSnapshot {
	doc, ok := w.handler.TextState()
	var surround surroundingText
	if ok {
		if doc.MarkStart >= 0 {
			// TextState presents the preedit in place of the original
			// selection. TextInput carries the committed document.
			cursor, anchor := value.SelEnd, value.SelStart
			if doc.SelectionReversed {
				cursor, anchor = anchor, cursor
			}
			surround = trimSurrounding(value.Text, cursor, anchor)
		} else {
			cursor, anchor := selectionOffsets(w.handler, value.ID, doc)
			surround = trimSurrounding(doc.Text, cursor, anchor)
		}
	}
	rect := textInputRectangle(w, value, doc.SelEnd)
	hint := uint32(0)
	if value.Multiline {
		hint = 0x200
	}
	return textInputSnapshot{surround: surround, rect: rect, hint: hint}
}

func selectionOffsets(h platform.Handler, id string, doc platform.TextState) (cursor, anchor int) {
	if doc.SelStart != doc.SelEnd {
		if provider, ok := h.(platform.TextLinesHandler); ok {
			if live, ok := provider.TextLines(id); ok && live.Text == doc.Text && live.Caret >= 0 && live.Anchor >= 0 {
				return live.Caret, live.Anchor
			}
		}
	}
	return doc.SelEnd, doc.SelStart
}

func textInputRectangle(w *window, value *platform.TextInput, offset int) [4]int32 {
	x, y, width, height := value.CaretX, value.CaretY, float32(1), value.CaretH
	if height <= 0 {
		var ok bool
		x, y, width, height, ok = w.handler.TextRect(offset, offset)
		if !ok || height <= 0 {
			x, y, width, height = value.X, value.Y, value.W, value.H
		}
	}
	// The client-drawn caption is part of the same surface as the content.
	// Input and layout already use its top-left logical coordinate.
	left, top := math.Floor(float64(x)), math.Floor(float64(y))
	right, bottom := math.Ceil(float64(x+width)), math.Ceil(float64(y+height))
	return [4]int32{int32(left), int32(top), max(1, int32(right-left)), max(1, int32(bottom-top))}
}

func (s *inputSeat) sendTextInput(next textInputSnapshot, enable bool, cause uint32) {
	if s.p != nil && s.p.skipNativeCleanup() {
		return
	}
	if !enable && next == s.sent {
		return
	}
	p, proxy := s.p, s.textInputProxy
	if enable {
		p.send(proxy, 1)
		cause = imeChangeOther
	}
	if enable || next.surround != s.sent.surround {
		if next.surround.valid || (!enable && s.sent.surround.valid) {
			r := next.surround
			p.sendString(proxy, 3, r.text, uintptr(r.cursor), uintptr(r.anchor))
		}
		p.send(proxy, 4, uintptr(cause))
	}
	if enable || next.hint != s.sent.hint {
		p.send(proxy, 5, uintptr(next.hint), 0)
	}
	if enable || next.rect != s.sent.rect {
		r := next.rect
		p.send(proxy, 6, uintptr(r[0]), uintptr(r[1]), uintptr(r[2]), uintptr(r[3]))
	}
	reason := "update"
	if enable {
		reason = "enable"
	}
	s.commitTextInput(reason)
	s.sent, s.cause = next, imeChangeOther
}

func (s *inputSeat) applyTextInput(serial uint32) {
	batch := s.batch
	s.batch = textInputBatch{}
	w, field, enabledAt := s.textWindow, s.field, s.enabledAt
	// Edits can synchronously change focus or enable a new generation,
	// even for the same field. Never deliver the rest of the old batch there.
	current := func() bool {
		return w != nil && !w.retiringInput && s.textWindow == w && s.field == field && s.enabledAt == enabledAt &&
			w.textInput != nil && !w.textInput.Secure && w.textInput.ID == field &&
			(s.keyboard == 0 || s.focused == w) && s.currentTextField()
	}
	if int32(serial-enabledAt) < 0 || !current() {
		return
	}
	h := w.handler
	s.waitForDone = serial != s.commits
	h.Preedit("", 0)
	if !current() {
		return
	}
	deleted := false
	if (batch.before != 0 || batch.after != 0) && s.sent.surround.valid {
		if doc, ok := h.TextState(); ok {
			cursor, anchor := selectionOffsets(h, s.field, doc)
			if !current() {
				return
			}
			start, end := min(cursor, anchor), max(cursor, anchor)
			left := textRuneFloor(doc.Text, start-int(batch.before))
			right := textRuneCeil(doc.Text, end+int(batch.after))
			if left < start || right > end {
				h.ReplaceText(left, right, doc.Text[start:end])
				if !current() {
					return
				}
				deleted = true
				if start != end {
					h.SelectText(left+anchor-start, left+cursor-start)
					if !current() {
						return
					}
				}
			}
		}
	}
	if batch.commit != "" {
		h.Text(batch.commit)
		if !current() {
			return
		}
	}
	// Compute surrounding text before inserting the replacement preedit.
	commitsBefore := s.commits
	next := textSnapshot(w, w.textInput)
	if !current() || s.commits != commitsBefore {
		return
	}
	if (deleted || batch.commit != "") && next.surround != s.sent.surround {
		s.cause = imeChangeInputMethod
	}
	if batch.preedit != "" {
		caret := len(batch.preedit)
		if batch.caret >= 0 {
			caret = textRuneFloor(batch.preedit, int(batch.caret))
		}
		h.Preedit(batch.preedit, caret)
		if !current() {
			return
		}
	}
	if !s.waitForDone && s.commits == commitsBefore && s.textInputProxy != 0 {
		s.sendTextInput(next, false, s.cause)
	}
}

func trimSurrounding(text string, cursor, anchor int) surroundingText {
	cursor, anchor = textRuneFloor(text, cursor), textRuneFloor(text, anchor)
	first, last := min(cursor, anchor), max(cursor, anchor)
	if last-first > maxSurroundingBytes {
		return surroundingText{}
	}
	start, end := 0, len(text)
	if end > maxSurroundingBytes {
		start = max(0, min(first-(maxSurroundingBytes-(last-first))/2, end-maxSurroundingBytes))
		start = min(first, textRuneCeil(text, start))
		end = textRuneFloor(text, min(end, start+maxSurroundingBytes))
	}
	part := text[start:end]
	if !utf8.ValidString(part) || strings.IndexByte(part, 0) >= 0 {
		return surroundingText{}
	}
	if len(part) != len(text) {
		part = strings.Clone(part)
	}
	return surroundingText{part, cursor - start, anchor - start, true}
}

func textRuneFloor(text string, offset int) int {
	offset = min(max(offset, 0), len(text))
	for offset > 0 && offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset--
	}
	return offset
}

func textRuneCeil(text string, offset int) int {
	offset = min(max(offset, 0), len(text))
	for offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset++
	}
	return offset
}

func waylandIMETrace() bool { return os.Getenv("AMBI_WAYLAND_IME_TRACE") == "1" }
