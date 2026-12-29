//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"log/slog"
	"math"
	"os"

	"github.com/linuxsong/ambi/internal/platform"
)

type seatTextInput struct {
	textInputProxy    uintptr
	textWindow        *window
	field             string // accessibility / legacy semantic ID
	fieldKey          uint64 // non-zero monotonic IME session key (D4672)
	resetSeq          uint32 // last CompositionResetSeq within session
	commits           uint32
	enabledAt         uint32
	waitForDone       bool
	preeditActive     bool // tracks whether Handler currently displays non-empty preedit
	cause             uint32
	sent              textInputSnapshot
	pendingSurround   surroundingText // committed surrounding computed during waitForDone
	commitSurroundSeq uint64          // window.textInputSeq matching pending/sent surrounding
	batch             textInputBatch
}

func (s seatTextInput) session() platform.TextInputSession {
	return platform.NewTextInputSession(s.fieldKey, s.field)
}

func (s *seatTextInput) clearLocalState() {
	s.field, s.fieldKey, s.resetSeq = "", 0, 0
	s.batch, s.sent = textInputBatch{}, textInputSnapshot{}
	s.pendingSurround, s.commitSurroundSeq = surroundingText{}, 0
	s.waitForDone = false
	s.preeditActive = false
	s.cause = imeChangeOther
}

type textInputSnapshot struct {
	surround surroundingText
	rect     [4]int32
	hint     uint32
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
	w.textInputSeq++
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
		s.resetTextInputForWindow(prev, false, true)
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
			s.resetTextInputForWindow(prev, false, true)
		}
	case 2: // preedit_string
		if len(a) < 3 {
			return
		}
		s.batch.preedit = nativeString(a[0])
		s.batch.cursorBegin, s.batch.cursorEnd = int32(a[1]), int32(a[2])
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
// SetTextInput call. TextInputSessionHandler (by FieldKey) takes precedence
// when available, falling back to TextInputFocusHandler / TextLinesHandler.
func (s *inputSeat) matchesTextField(w *window, session platform.TextInputSession, fieldID string, allowHidden bool) bool {
	if !session.Active() || w == nil || w.closed || (!allowHidden && w.hidden) || w.handler == nil {
		return false
	}
	if allowHidden {
		// hideSurface marks w.hidden = true before clearing the final preedit,
		// so production focus/session handlers return false.
		// Verify against the window's active text-input binding instead.
		return w.textInput != nil && platform.TextInputSessionOf(w.textInput) == session
	}
	if live, checked := platform.CheckTextInputSession(w.handler, session, fieldID); checked {
		return live
	}
	if fieldID != "" {
		if w.textInput != nil && w.textInput.ID == fieldID && w.hasWebHost(fieldID) {
			return true
		}
		if text, ok := w.handler.(platform.TextLinesHandler); ok {
			_, found := text.TextLines(fieldID)
			return found
		}
	}
	return true
}

func (s *inputSeat) resetTextInput(disable bool) {
	s.resetTextInputForWindow(s.textWindow, disable, true)
}

func (s *inputSeat) resetTextInputForWindow(w *window, disable, notifyPreedit bool) {
	var tiSeq uint64
	if w != nil {
		tiSeq = w.textInputSeq
	}
	prevSession := s.session()
	prevField := s.field
	// Clear internal state before protocol disable and synchronous Preedit
	// dispatch so reentrant SetTextInput/Close never observes stale state or
	// gets overwritten when Preedit returns.
	s.clearLocalState()
	if !prevSession.Active() {
		return
	}
	if disable && s.textInputProxy != 0 && s.p != nil && !s.p.skipNativeCleanup() {
		s.p.send(s.textInputProxy, 2)
		s.commitTextInput("disable")
	}
	if !notifyPreedit || !s.matchesTextField(w, prevSession, prevField, false) {
		return
	}
	if w == nil || w.closed || w.hidden || w.retiringInput || w.handler == nil || w.textInputSeq != tiSeq || s.session().Active() {
		return
	}
	w.handler.Preedit(platform.PreeditEvent{})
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
	want := platform.TextInputSessionOf(value)
	if !want.Active() {
		return false
	}
	if s.textWindow != w || s.textInputProxy == 0 || s.waitForDone {
		return false
	}
	if s.p != nil && s.p.skipNativeCleanup() {
		return false
	}
	cur := w.textInput
	return cur != nil && !cur.Secure && platform.TextInputSessionOf(cur) == want
}

func (s *inputSeat) syncTextInput() {
	w := s.textWindow
	if w == nil || s.textInputProxy == 0 {
		return
	}
	entrySeq := w.textInputSeq
	value := w.textInput
	mode := waylandSyncAction(s.session(), s.resetSeq, value)
	if mode == waylandSyncDisable || w.closed || w.hidden {
		s.resetTextInput(true)
		return
	}
	switch mode {
	case waylandSyncSwitchSession:
		s.resetTextInput(true)
		if w.textInputSeq != entrySeq || !s.canSyncTextInput(w, value) {
			return
		}
	case waylandSyncResetSameSession:
		// Same-session CompositionResetSeq resets native IME silently without
		// echoing Preedit("") back into Handler (P1-2).
		s.resetTextInputForWindow(w, true, false)
		if w.textInputSeq != entrySeq || !s.canSyncTextInput(w, value) {
			return
		}
	case waylandSyncUpdate, waylandSyncDisable:
	}
	if w.textInputSeq != entrySeq || !s.canSyncTextInput(w, value) {
		return
	}
	value = w.textInput
	tiSeq := w.textInputSeq
	want := platform.TextInputSessionOf(value)
	enable := !s.session().Active()
	commitsBefore := s.commits
	next := textSnapshot(w, value)
	// Re-verify liveness, binding, and session generation after synchronous
	// handler queries before sending enable/update + commit.
	if !s.canSyncTextInput(w, value) || s.commits != commitsBefore || w.textInputSeq != tiSeq {
		return
	}
	curSession := s.session()
	if (enable && curSession.Active()) || (!enable && curSession != want) {
		return
	}
	latest := w.textInput
	fallbackCause := s.cause
	if enable {
		fallbackCause = imeChangeOther
	}
	cause := waylandChangeCause(latest, fallbackCause)
	s.sendTextInput(next, enable, cause)
	s.cause = imeChangeOther
	if enable {
		s.enabledAt = s.commits
	}
	s.pendingSurround = surroundingText{}
	s.commitSurroundSeq = tiSeq
	s.field = latest.ID
	s.fieldKey = latest.FieldKey
	s.resetSeq = latest.CompositionResetSeq
}

func textSnapshot(w *window, value *platform.TextInput) textInputSnapshot {
	return textSnapshotWithFallback(w, value, surroundingText{}, false)
}

func textSnapshotWithFallback(w *window, value *platform.TextInput, fallback surroundingText, afterCommit bool) textInputSnapshot {
	doc, ok := w.handler.TextState()
	var surround surroundingText
	if ok {
		surround = waylandCommittedSurrounding(doc, value, fallback, afterCommit, func() (int, int) {
			return selectionOffsets(w.handler, value.ID, doc)
		})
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
	w, session, fieldID, enabledAt := s.textWindow, s.session(), s.field, s.enabledAt
	// Edits can synchronously change focus or enable a new generation,
	// even for the same field. Never deliver the rest of the old batch there.
	localCurrent := func() bool {
		return w != nil && !w.closed && !w.hidden && !w.retiringInput &&
			s.textWindow == w && s.session() == session && s.enabledAt == enabledAt &&
			w.textInput != nil && !w.textInput.Secure && platform.TextInputSessionOf(w.textInput) == session &&
			(s.keyboard == 0 || s.focused == w)
	}
	current := func() bool {
		if !localCurrent() {
			return false
		}
		if !s.matchesTextField(w, session, fieldID, false) {
			return false
		}
		return localCurrent()
	}
	if int32(serial-enabledAt) < 0 || !current() {
		return
	}
	h := w.handler
	s.waitForDone = serial != s.commits
	commitsBefore := s.commits
	commitEv, isCommit := waylandIMECommitEvent(batch, s.sent.surround.valid)
	if isCommit {
		s.preeditActive = commitEv.HasNextPreedit && commitEv.NextPreedit.Text != ""
		h.IMECommit(commitEv)
	} else {
		ev := waylandPreeditEvent(batch.preedit, batch.cursorBegin, batch.cursorEnd)
		if ev.Text != "" || s.preeditActive {
			s.preeditActive = ev.Text != ""
			h.Preedit(ev)
		}
	}
	if !current() || s.commits != commitsBefore {
		return
	}
	ti, tiSeq := w.textInput, w.textInputSeq
	fallback := waylandPreeditFallback(tiSeq, s.commitSurroundSeq, s.pendingSurround, s.sent.surround)
	next := textSnapshotWithFallback(w, ti, fallback, isCommit)
	if !current() || s.commits != commitsBefore || w.textInputSeq != tiSeq {
		return
	}
	if isCommit {
		s.pendingSurround = next.surround
		s.commitSurroundSeq = tiSeq
		if next.surround != s.sent.surround {
			s.cause = imeChangeInputMethod
		}
	}
	if !s.waitForDone && s.commits == commitsBefore && s.textInputProxy != 0 {
		cause := waylandDoneChangeCause(isCommit, tiSeq, s.commitSurroundSeq, ti, s.cause)
		s.sendTextInput(next, false, cause)
		s.cause = imeChangeOther
		s.pendingSurround = surroundingText{}
		s.commitSurroundSeq = tiSeq
	}
}

func waylandIMETrace() bool { return os.Getenv("AMBI_WAYLAND_IME_TRACE") == "1" }
