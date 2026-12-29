//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"log/slog"
	"math"
	"os"

	"github.com/linuxsong/ambi/internal/platform"
)

type waylandWirePhase uint8

const (
	wireIdle waylandWirePhase = iota
	wireNeedDisable
	wireAwaitingDisableDone
)

type seatTextInput struct {
	textInputProxy    uintptr
	textWindow        *window
	field             string // optional accessibility semantic ID
	session           uint64 // process-wide monotonic non-zero IME session token (D4676)
	seatTargetRev     uint64 // per-seat binding/lifecycle epoch isolated across seats
	commits           uint32
	enabledAt         uint32
	waitForDone       bool
	wirePhase         waylandWirePhase
	pendingWindow     *window // entered window awaiting disable barrier completion
	pendingWinRev     uint64  // window.textWindowRev captured when queued
	preeditActive     bool    // tracks whether Handler currently displays non-empty preedit
	cause             uint32
	sent              textInputSnapshot
	pendingSurround   surroundingText // committed surrounding computed during waitForDone
	commitSurroundRev uint64          // window.textWindowRev matching pending/sent surrounding
	syncedWinRev      uint64          // window.textWindowRev last synced to compositor
	batch             textInputBatch
}

func (s *seatTextInput) clearSessionLocalState() {
	s.field, s.session = "", 0
	s.batch, s.sent = textInputBatch{}, textInputSnapshot{}
	s.pendingSurround, s.commitSurroundRev, s.syncedWinRev = surroundingText{}, 0, 0
	s.preeditActive = false
	s.cause = imeChangeOther
}

func (s *seatTextInput) clearAllLocalState() {
	s.clearSessionLocalState()
	s.waitForDone = false
	s.wirePhase = wireIdle
	s.pendingWindow, s.pendingWinRev = nil, 0
}

func (w *window) currentTextInput() *platform.TextInput {
	if w == nil || !w.hasTextInput {
		return nil
	}
	return &w.textInput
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
	prev, hadPrev := w.textInput, w.hasTextInput
	if value != nil {
		w.textInput = *value
		w.hasTextInput = true
	} else {
		w.textInput = platform.TextInput{}
		w.hasTextInput = false
	}
	// Updating only accessibility ID under the same active non-zero Session
	// never bumps textWindowRev, disrupts composition, or emits protocol ops.
	if hadPrev && value != nil && platform.ActiveIMESession(&prev) != 0 && waylandTextInputSemanticEqual(prev, *value) {
		if !w.closed && w.p != nil && w.p.input != nil {
			for _, s := range w.p.input.seats {
				if s.textWindow == w && s.session == value.Session {
					s.field = value.ID
				}
			}
		}
		return
	}
	w.textWindowRev++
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
		s.freezeUnboundWindow(prev, true)
		if s.textInputProxy == 0 || s.p == nil {
			return
		}
		next := s.p.windows[a[0]]
		if next == nil || next.closed || next.retiringInput {
			return
		}
		s.textWindow = next
		s.seatTargetRev++
		s.syncTextInput()
	case 1: // leave (text-input-unstable-v3.xml:347-356: never emit wire disable+commit)
		if len(a) < 1 {
			return
		}
		if s.textWindow != nil && a[0] != 0 && s.textWindow.surface == a[0] {
			prev := s.textWindow
			s.textWindow = nil
			s.freezeUnboundWindow(prev, true)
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

// freezeUnboundWindow locally retires a seat whose surface left or whose proxy
// disconnected without issuing any wire disable+commit (D4676 P0-1).
func (s *inputSeat) freezeUnboundWindow(w *window, notifyPreedit bool) {
	var winRev uint64
	if w != nil {
		winRev = w.textWindowRev
	}
	prevSession := s.session
	prevPreedit := s.preeditActive
	s.seatTargetRev++
	s.clearAllLocalState()
	if prevSession == 0 || !notifyPreedit || !prevPreedit {
		return
	}
	if w == nil || w.closed || w.hidden || w.retiringInput || w.handler == nil || w.textWindowRev != winRev || s.session != 0 {
		return
	}
	if platform.ActiveIMESession(w.currentTextInput()) != prevSession {
		return
	}
	w.handler.Preedit(platform.PreeditEvent{Session: prevSession})
}

// beginWireDisable freezes the current enabled session on an entered surface
// and enforces the two-phase done barrier so at most one unacknowledged commit
// is ever in flight on the wire (text-input-unstable-v3.xml:446-456, D4676 P0-2).
func (s *inputSeat) beginWireDisable(w *window, queueTarget bool) {
	wasWaiting := s.waitForDone
	prevSession := s.session
	s.seatTargetRev++
	s.clearSessionLocalState()
	if queueTarget && w != nil {
		s.pendingWindow, s.pendingWinRev = w, w.textWindowRev
	} else {
		s.pendingWindow, s.pendingWinRev = nil, 0
	}
	if prevSession == 0 {
		return
	}
	if s.textInputProxy == 0 || s.p == nil || s.p.skipNativeCleanup() {
		s.wirePhase = wireIdle
		s.waitForDone = false
		s.pendingWindow, s.pendingWinRev = nil, 0
		return
	}
	if wasWaiting {
		s.wirePhase = wireNeedDisable
		s.waitForDone = true
		return
	}
	s.p.send(s.textInputProxy, 2)
	s.commitTextInput("disable")
	s.wirePhase = wireAwaitingDisableDone
	s.waitForDone = true
}

func (s *inputSeat) resetTextInput(disable bool) {
	if disable {
		s.beginWireDisable(s.textWindow, false)
		return
	}
	s.freezeUnboundWindow(s.textWindow, false)
}

func (s *inputSeat) commitTextInput(reason string) {
	s.p.send(s.textInputProxy, 7)
	s.commits++
	if s.p.imeTrace {
		slog.Info("Wayland text-input commit", "serial", s.commits, "reason", reason)
	}
}

func (s *inputSeat) canSyncTextInput(w *window, want uint64) bool {
	if w == nil || want == 0 || w.closed || w.hidden || w.retiringInput || w.handler == nil {
		return false
	}
	if s.textWindow != w || s.textInputProxy == 0 || s.waitForDone || s.wirePhase != wireIdle {
		return false
	}
	if s.p != nil && s.p.skipNativeCleanup() {
		return false
	}
	return platform.ActiveIMESession(w.currentTextInput()) == want
}

func (s *inputSeat) syncTextInput() {
	w := s.textWindow
	if w == nil || s.textInputProxy == 0 {
		return
	}
	if s.wirePhase != wireIdle {
		s.pendingWindow, s.pendingWinRev = w, w.textWindowRev
		return
	}
	value := w.currentTextInput()
	mode := waylandSyncAction(s.session, value)
	if mode == waylandSyncDisable || w.closed || w.hidden {
		s.beginWireDisable(w, false)
		return
	}
	if mode == waylandSyncSwitchSession {
		s.beginWireDisable(w, true)
		return
	}
	want := platform.ActiveIMESession(value)
	if !s.canSyncTextInput(w, want) {
		return
	}
	ti := *value
	tiRev := w.textWindowRev
	entrySeatRev := s.seatTargetRev
	enable := s.session == 0
	if !enable && s.syncedWinRev == tiRev {
		s.field = ti.ID
		return
	}
	commitsBefore := s.commits
	next := textSnapshot(w, want, &ti)
	// Re-verify liveness, seat/window revisions, and wire phase after
	// synchronous handler queries before sending enable/update + commit.
	if !s.canSyncTextInput(w, want) || s.commits != commitsBefore || s.seatTargetRev != entrySeatRev || w.textWindowRev != tiRev {
		return
	}
	if (enable && s.session != 0) || (!enable && s.session != want) {
		return
	}
	fallbackCause := s.cause
	if enable {
		fallbackCause = imeChangeOther
	}
	cause := waylandChangeCause(&ti, fallbackCause)
	s.sendTextInput(next, enable, cause)
	s.cause = imeChangeOther
	if enable {
		s.enabledAt = s.commits
	}
	s.pendingSurround = surroundingText{}
	s.commitSurroundRev = tiRev
	s.syncedWinRev = tiRev
	s.field = ti.ID
	s.session = want
}

func (s *inputSeat) handleWireBarrierDone(serial uint32) bool {
	if s.wirePhase == wireIdle {
		return false
	}
	if serial != s.commits {
		return true
	}
	if s.wirePhase == wireNeedDisable {
		if s.textWindow == nil || s.textWindow.closed || s.textInputProxy == 0 || s.p == nil || s.p.skipNativeCleanup() {
			s.clearAllLocalState()
			return true
		}
		// Emit exactly one disable+commit and wait for its matching done
		// before enabling any queued target (D4676 P0-2).
		s.p.send(s.textInputProxy, 2)
		s.commitTextInput("disable")
		s.wirePhase = wireAwaitingDisableDone
		s.waitForDone = true
		return true
	}
	// wireAwaitingDisableDone: disable has been acknowledged by compositor.
	s.wirePhase = wireIdle
	s.waitForDone = false
	s.pendingWindow, s.pendingWinRev = nil, 0
	if w := s.textWindow; w != nil && !w.closed && !w.hidden && !w.retiringInput && platform.ActiveIMESession(w.currentTextInput()) != 0 {
		s.syncTextInput()
	}
	return true
}

func textSnapshot(w *window, session uint64, value *platform.TextInput) textInputSnapshot {
	return textSnapshotWithFallback(w, session, value, surroundingText{}, false)
}

func textSnapshotWithFallback(w *window, session uint64, value *platform.TextInput, fallback surroundingText, afterCommit bool) textInputSnapshot {
	doc, ok := platform.QueryTextState(w.handler, session)
	var surround surroundingText
	if ok {
		surround = waylandCommittedSurrounding(doc, value, fallback, afterCommit)
	}
	rect := textInputRectangle(w, session, value, doc.SelEnd)
	hint := uint32(0)
	if value != nil && value.Multiline {
		hint = 0x200
	}
	return textInputSnapshot{surround: surround, rect: rect, hint: hint}
}

func textInputRectangle(w *window, session uint64, value *platform.TextInput, offset int) [4]int32 {
	x, y, width, height := value.CaretX, value.CaretY, float32(1), value.CaretH
	if height <= 0 {
		var ok bool
		x, y, width, height, ok = platform.QueryTextRect(w.handler, session, offset, offset)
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
	if s.handleWireBarrierDone(serial) {
		return
	}
	w, session, enabledAt, seatRev := s.textWindow, s.session, s.enabledAt, s.seatTargetRev
	current := func() bool {
		return session != 0 && w != nil && !w.closed && !w.hidden && !w.retiringInput &&
			w.handler != nil && s.textWindow == w && s.session == session &&
			s.enabledAt == enabledAt && s.seatTargetRev == seatRev && s.wirePhase == wireIdle &&
			platform.ActiveIMESession(w.currentTextInput()) == session &&
			(s.keyboard == 0 || s.focused == w)
	}
	if int32(serial-enabledAt) < 0 || !current() {
		return
	}
	h := w.handler
	s.waitForDone = serial != s.commits
	commitsBefore := s.commits
	commitEv, isCommit := waylandIMECommitEvent(session, batch, s.sent.surround.valid)
	if isCommit {
		s.preeditActive = commitEv.HasNextPreedit && commitEv.NextPreedit.Text != ""
		h.IMECommit(commitEv)
	} else {
		ev := waylandPreeditEvent(session, batch.preedit, batch.cursorBegin, batch.cursorEnd)
		if ev.Text != "" || s.preeditActive {
			s.preeditActive = ev.Text != ""
			h.Preedit(ev)
		}
	}
	if !current() || s.commits != commitsBefore {
		return
	}
	tiVal := *w.currentTextInput()
	tiRev := w.textWindowRev
	fallback := waylandPreeditFallback(tiRev, s.commitSurroundRev, s.pendingSurround, s.sent.surround)
	next := textSnapshotWithFallback(w, session, &tiVal, fallback, isCommit)
	if !current() || s.commits != commitsBefore || w.textWindowRev != tiRev {
		return
	}
	if isCommit {
		s.pendingSurround = next.surround
		s.commitSurroundRev = tiRev
		if next.surround != s.sent.surround {
			s.cause = imeChangeInputMethod
		}
	}
	if !s.waitForDone && s.commits == commitsBefore && s.textInputProxy != 0 {
		cause := waylandDoneChangeCause(isCommit, tiRev, s.commitSurroundRev, &tiVal, s.cause)
		s.sendTextInput(next, false, cause)
		s.cause = imeChangeOther
		s.pendingSurround = surroundingText{}
		s.commitSurroundRev = tiRev
		s.syncedWinRev = tiRev
	}
}

func waylandIMETrace() bool { return os.Getenv("AMBI_WAYLAND_IME_TRACE") == "1" }
