//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestSurroundingTextUTF8Boundaries(t *testing.T) {
	text := strings.Repeat("a🙂中", 1400)
	for _, offsets := range [][2]int{{0, 0}, {1, 1}, {5606, 5594}, {len(text), len(text)}, {5594, 5606}} {
		cursor, anchor := textRuneFloor(text, offsets[0]), textRuneFloor(text, offsets[1])
		got := trimSurrounding(text, offsets[0], offsets[1])
		if !got.valid || len(got.text) > 4000 || !utf8.ValidString(got.text) {
			t.Fatalf("invalid cropped surrounding (%d, %d), length %d", cursor, anchor, len(got.text))
		}
		start := cursor - got.cursor
		if start < 0 || start+len(got.text) > len(text) || got.text != text[start:start+len(got.text)] ||
			got.anchor != anchor-start {
			t.Fatalf("invalid offsets (%d, %d) in cropped document", got.cursor, got.anchor)
		}
	}
	if trimSurrounding(text, 0, len(text)).valid {
		t.Fatal("a selection exceeding the protocol limit must not be advertised")
	}
}

func TestIMESelectionDirectionWithoutTextLines(t *testing.T) {
	value := &platform.TextInput{Session: 1, ID: "a", Text: "a中z", SelStart: 1, SelEnd: 4, CaretH: 16}
	h := &imeRecorder{session: 1, id: "a", doc: platform.TextState{Text: "axz", SelStart: 2, SelEnd: 2, MarkStart: 1, MarkEnd: 2}}
	w := &window{handler: h}
	for _, reversed := range []bool{false, true} {
		h.doc.SelectionReversed = reversed
		got := textSnapshot(w, 1, value).surround
		want := surroundingText{value.Text, 4, 1, true}
		if reversed {
			want.cursor, want.anchor = 1, 4
		}
		if got != want {
			t.Fatalf("marked reversed=%v: got %+v, want %+v", reversed, got, want)
		}
	}
	// Non-marked selections also consume TextState.SelectionReversed directly (D4676).
	h.doc = platform.TextState{Text: "a中z", SelStart: 1, SelEnd: 4, MarkStart: -1, MarkEnd: -1, SelectionReversed: true}
	if got := textSnapshot(w, 1, value).surround; got != (surroundingText{"a中z", 1, 4, true}) {
		t.Fatalf("non-marked reversed selection = %+v, want cursor=1 anchor=4", got)
	}
}

type imeRecorder struct {
	platform.Handler
	session uint64
	id      string
	doc     platform.TextState
	events  []string
	after   func()
}

type changingIMEFocus struct {
	imeRecorder
	onClear func()
}

func (h *changingIMEFocus) Preedit(e platform.PreeditEvent) {
	h.imeRecorder.Preedit(e)
	if e.Text == "" && h.onClear != nil {
		h.onClear()
	}
}
func (h *changingIMEFocus) IMECommit(e platform.IMECommitEvent) {
	h.imeRecorder.IMECommit(e)
	if h.onClear != nil {
		h.onClear()
	}
}

func TestIMEFocusChangeWithinBatch(t *testing.T) {
	for _, reenable := range []bool{false, true} {
		h := &changingIMEFocus{}
		h.session, h.id = 1, "web"
		p := &Platform{client: &client{
			version: func(uintptr) uint32 { return 1 },
			marshal: func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr {
				t.Fatal("synchronized an obsolete input batch")
				return 0
			},
		}}
		w := &window{p: p, handler: h, textInput: platform.TextInput{Session: 1, ID: "web"}, hasTextInput: true}
		s := &inputSeat{input: &input{p: p}}
		s.textInputProxy, s.textWindow, s.session, s.field, s.enabledAt, s.commits = 9, w, 1, "web", 1, 1
		h.onClear = func() {
			if reenable {
				s.enabledAt, s.commits = 3, 3
			} else {
				w.textInput = platform.TextInput{Session: 2, ID: "editor"}
				h.session = 2
			}
		}
		s.batch = textInputBatch{commit: "old", preedit: "next", cursorBegin: 4, cursorEnd: 4}
		s.applyTextInput(1)
		if !slices.Equal(h.events, []string{`imecommit del=0,0 text="old" next="next"@4`}) || s.batch != (textInputBatch{}) {
			t.Fatalf("reenable=%v: unexpected batch outcome: %v", reenable, h.events)
		}
	}
}

func (h *imeRecorder) TextStateFor(session uint64) (platform.TextState, bool) {
	if session == 0 || (h.session != 0 && h.session != session) {
		return platform.TextState{}, false
	}
	return h.doc, true
}
func (h *imeRecorder) TextRectFor(session uint64, _, _ int) (float32, float32, float32, float32, bool) {
	if session == 0 || (h.session != 0 && h.session != session) {
		return 0, 0, 0, 0, false
	}
	return 0, 0, 1, 16, true
}
func (h *imeRecorder) TextIndexAtFor(uint64, float32, float32) int { return -1 }
func (h *imeRecorder) record(event string) {
	h.events = append(h.events, event)
	if h.after != nil {
		h.after()
	}
}

func formatPreeditTag(e platform.PreeditEvent) string {
	switch {
	case e.Text == "":
		return `""@0`
	case !e.HasSelection:
		return fmt.Sprintf("%q@none", e.Text)
	case e.SelStart != e.SelEnd:
		return fmt.Sprintf("%q@%d-%d", e.Text, e.SelStart, e.SelEnd)
	default:
		return fmt.Sprintf("%q@%d", e.Text, e.SelEnd)
	}
}

func (h *imeRecorder) committedText() string {
	if h.doc.MarkStart >= 0 && h.doc.MarkStart <= h.doc.MarkEnd && h.doc.MarkEnd <= len(h.doc.Text) {
		return h.doc.Text[:h.doc.MarkStart] + h.doc.Text[h.doc.MarkEnd:]
	}
	return h.doc.Text
}

func (h *imeRecorder) Preedit(e platform.PreeditEvent) {
	if h.session != 0 && e.Session != h.session {
		return
	}
	if h.doc.MarkStart >= 0 && h.doc.MarkStart <= h.doc.MarkEnd && h.doc.MarkEnd <= len(h.doc.Text) {
		h.doc.Text = h.doc.Text[:h.doc.MarkStart] + h.doc.Text[h.doc.MarkEnd:]
		h.doc.SelStart, h.doc.SelEnd = h.doc.MarkStart, h.doc.MarkStart
	}
	if e.Text == "" {
		h.doc.MarkStart, h.doc.MarkEnd = -1, -1
		h.record(`preedit "" 0`)
		return
	}
	pos := h.doc.SelStart
	h.doc.Text = h.doc.Text[:pos] + e.Text + h.doc.Text[h.doc.SelEnd:]
	h.doc.MarkStart, h.doc.MarkEnd = pos, pos+len(e.Text)
	if e.HasSelection {
		h.doc.SelStart, h.doc.SelEnd = pos+e.SelStart, pos+e.SelEnd
	} else {
		h.doc.SelStart, h.doc.SelEnd = h.doc.MarkEnd, h.doc.MarkEnd
	}
	switch {
	case !e.HasSelection:
		h.record(fmt.Sprintf("preedit %q none", e.Text))
	case e.SelStart != e.SelEnd:
		h.record(fmt.Sprintf("preedit %q %d-%d", e.Text, e.SelStart, e.SelEnd))
	default:
		h.record(fmt.Sprintf("preedit %q %d", e.Text, e.SelEnd))
	}
}

func (h *imeRecorder) IMECommit(e platform.IMECommitEvent) {
	if h.session != 0 && e.Session != h.session {
		return
	}
	if h.doc.MarkStart >= 0 && h.doc.MarkStart <= h.doc.MarkEnd && h.doc.MarkEnd <= len(h.doc.Text) {
		h.doc.Text = h.doc.Text[:h.doc.MarkStart] + h.doc.Text[h.doc.MarkEnd:]
		h.doc.SelStart, h.doc.SelEnd = h.doc.MarkStart, h.doc.MarkStart
		h.doc.MarkStart, h.doc.MarkEnd = -1, -1
	}
	if e.DeleteBefore > 0 || e.DeleteAfter > 0 {
		start, end := min(h.doc.SelStart, h.doc.SelEnd), max(h.doc.SelStart, h.doc.SelEnd)
		left := textRuneFloor(h.doc.Text, start-e.DeleteBefore)
		right := textRuneCeil(h.doc.Text, end+e.DeleteAfter)
		h.doc.Text = h.doc.Text[:left] + h.doc.Text[start:end] + h.doc.Text[right:]
		h.doc.SelStart, h.doc.SelEnd = left, left+(end-start)
	}
	if e.Text != "" {
		start := min(h.doc.SelStart, h.doc.SelEnd)
		end := max(h.doc.SelStart, h.doc.SelEnd)
		h.doc.Text = h.doc.Text[:start] + e.Text + h.doc.Text[end:]
		h.doc.SelStart, h.doc.SelEnd = start+len(e.Text), start+len(e.Text)
	}
	if e.HasNextPreedit && e.NextPreedit.Text != "" {
		pos := h.doc.SelStart
		h.doc.Text = h.doc.Text[:pos] + e.NextPreedit.Text + h.doc.Text[h.doc.SelEnd:]
		h.doc.MarkStart, h.doc.MarkEnd = pos, pos+len(e.NextPreedit.Text)
		if e.NextPreedit.HasSelection {
			h.doc.SelStart, h.doc.SelEnd = pos+e.NextPreedit.SelStart, pos+e.NextPreedit.SelEnd
		} else {
			h.doc.SelStart, h.doc.SelEnd = h.doc.MarkEnd, h.doc.MarkEnd
		}
		h.record(fmt.Sprintf("imecommit del=%d,%d text=%q next=%s", e.DeleteBefore, e.DeleteAfter, e.Text, formatPreeditTag(e.NextPreedit)))
		return
	}
	h.record(fmt.Sprintf("imecommit del=%d,%d text=%q", e.DeleteBefore, e.DeleteAfter, e.Text))
}
func (h *imeRecorder) ReplaceText(start, end int, text string) {
	h.doc.Text = h.doc.Text[:start] + text + h.doc.Text[end:]
	h.doc.SelStart, h.doc.SelEnd = start+len(text), start+len(text)
	h.record(fmt.Sprintf("replace %d %d %q", start, end, text))
}
func (h *imeRecorder) SelectText(start, end int) {
	h.doc.SelStart, h.doc.SelEnd = start, end
	h.record(fmt.Sprintf("select %d %d", start, end))
}
func (h *imeRecorder) Text(text string) {
	start := h.doc.SelStart
	h.doc.Text = h.doc.Text[:start] + text + h.doc.Text[h.doc.SelEnd:]
	h.doc.SelStart, h.doc.SelEnd = start+len(text), start+len(text)
	h.record(fmt.Sprintf("text %q", text))
}

func TestTextInputBatchStopsOnFocusChange(t *testing.T) {
	cases := []string{"text_window_left", "live_session_change", "window_closed", "secure", "reenabled"}
	for i, name := range cases {
		t.Run(name, func(t *testing.T) {
			h := &imeRecorder{session: 1, id: "a", doc: platform.TextState{Text: "abc", SelStart: 1, SelEnd: 2, MarkStart: -1, MarkEnd: -1}}
			p := &Platform{client: &client{
				version: func(uintptr) uint32 { return 1 },
				marshal: func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr {
					t.Fatal("synchronized an obsolete input batch")
					return 0
				},
			}}
			w := &window{p: p, handler: h, textInput: platform.TextInput{Session: 1, ID: "a", CaretH: 16}, hasTextInput: true}
			s := &inputSeat{input: &input{p: p}, focused: w, keyboard: 1}
			s.textInputProxy, s.textWindow, s.session, s.field, s.enabledAt, s.commits = 9, w, 1, "a", 1, 1
			s.sent.surround = trimSurrounding("abc", 2, 1)
			s.batch = textInputBatch{before: 1, after: 1, commit: "X", preedit: "y", cursorBegin: 1, cursorEnd: 1}
			h.after = func() {
				switch i {
				case 0:
					s.textWindow = nil
				case 1:
					w.textInput.Session = 2
					h.session = 2
				case 2:
					w.closed = true
				case 3:
					w.textInput.Secure = true
				case 4:
					s.enabledAt++ // The same field was enabled again.
				}
			}
			s.applyTextInput(1)
			want := []string{`imecommit del=1,1 text="X" next="y"@1`}
			if !slices.Equal(h.events, want) || s.batch != (textInputBatch{}) || s.commits != 1 {
				t.Fatalf("events = %v, batch = %+v, commits = %d", h.events, s.batch, s.commits)
			}
		})
	}
}

func TestTextInputTransaction(t *testing.T) {
	var ops []uint32
	var changes []uint32
	var rect [4]int32
	p := &Platform{client: &client{
		version: func(uintptr) uint32 { return 1 },
		marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, args *uintptr) uintptr {
			ops = append(ops, op)
			switch op {
			case 4:
				changes = append(changes, uint32(*args))
			case 6:
				for i, v := range unsafe.Slice(args, 4) {
					rect[i] = int32(v)
				}
			}
			return 0
		},
	}}
	h := &imeRecorder{session: 1, id: "a", doc: platform.TextState{Text: "aé中b", SelStart: 6, SelEnd: 6, MarkStart: -1, MarkEnd: -1}}
	w := &window{p: p, handler: h, scale: 1.5}
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	s := &inputSeat{input: p.input}
	s.textInputProxy, s.textWindow = 9, w
	p.input.seats[1] = s
	a := &platform.TextInput{Session: 1, ID: "a", Multiline: true, CaretX: 10.25, CaretY: 38, CaretH: 16}
	w.SetTextInput(a)
	if !slices.Equal(ops, []uint32{1, 3, 4, 5, 6, 7}) || rect != ([4]int32{10, 38, 2, 16}) ||
		s.sent.hint != 0x200 || s.commits != 1 {
		t.Fatalf("enable requests %v rect %v state %+v", ops, rect, s.sent)
	}
	for range 15 {
		w.SetTextInput(a)
	}
	if s.commits != 1 {
		t.Fatal("an unchanged field committed during idle frames")
	}
	s.batch = textInputBatch{commit: "X", preedit: "拼", cursorBegin: -1, cursorEnd: -1, before: 2, after: 1}
	s.applyTextInput(1)
	want := []string{`imecommit del=2,1 text="X" next="拼"@none`}
	if !slices.Equal(h.events, want) || h.committedText() != "aéX" || s.commits != 2 ||
		!slices.Equal(changes, []uint32{imeChangeOther, imeChangeInputMethod}) {
		t.Fatalf("handler events %v, document %q commits %d causes %v", h.events, h.committedText(), s.commits, changes)
	}
	s.batch = textInputBatch{commit: "Y"}
	s.applyTextInput(1)
	if h.committedText() != "aéXY" || s.commits != 2 {
		t.Fatal("same-field stale serial should apply edits and defer synchronization")
	}
	s.applyTextInput(2)
	if s.commits != 3 || s.sent.surround.text != "aéXY" {
		t.Fatal("matching serial should synchronize the deferred state")
	}
	// A click may switch the UI's active session before the next SetTextInput frame;
	// events carry Session: 1 so the handler drops them cleanly.
	h.session, h.id, h.events = 2, "b", nil
	s.batch = textInputBatch{commit: "stale"}
	s.applyTextInput(3)
	if len(h.events) != 0 {
		t.Fatalf("late event applied to a new active session: %v", h.events)
	}
	w.SetTextInput(&platform.TextInput{Session: 2, ID: "b", CaretH: 16})
	// Standard FIFO switch: disable+commit immediately followed by enable+state+commit (D4679).
	if s.session != 2 || s.enabledAt != s.commits {
		t.Fatalf("direct FIFO session switch failed: session=%d enabledAt=%d commits=%d", s.session, s.enabledAt, s.commits)
	}
	serial := s.commits
	s.batch = textInputBatch{commit: "stale"}
	s.applyTextInput(serial - 1)
	if len(h.events) != 0 {
		t.Fatalf("late event of a disabled generation got through: %v", h.events)
	}
	w.SetTextInput(&platform.TextInput{Session: 3, ID: "password", Secure: true})
	if s.session != 0 || s.field != "" || !slices.Equal(ops[len(ops)-2:], []uint32{2, 7}) {
		t.Fatal("a secure field must disable text-input")
	}
}

type reentrantIMEHandler struct {
	imeRecorder
	onPreedit   func()
	onTextState func()
	onTextRect  func()
	closedCalls int
	visChanges  []bool
}

func (h *reentrantIMEHandler) Preedit(e platform.PreeditEvent) {
	h.imeRecorder.Preedit(e)
	if h.onPreedit != nil {
		h.onPreedit()
	}
}

func (h *reentrantIMEHandler) IMECommit(e platform.IMECommitEvent) {
	h.imeRecorder.IMECommit(e)
}

func (h *reentrantIMEHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState()
	}
	return h.imeRecorder.TextStateFor(session)
}

func (h *reentrantIMEHandler) TextRectFor(session uint64, start, end int) (float32, float32, float32, float32, bool) {
	if h.onTextRect != nil {
		h.onTextRect()
	}
	return h.imeRecorder.TextRectFor(session, start, end)
}

func (h *reentrantIMEHandler) Closed() { h.closedCalls++ }

func (h *reentrantIMEHandler) VisibilityChanged(visible bool) {
	h.visChanges = append(h.visChanges, visible)
}

func newReentrantIMEHandler(text string, sel int) *reentrantIMEHandler {
	h := &reentrantIMEHandler{}
	h.session = 1
	h.id = "a"
	h.doc = platform.TextState{Text: text, SelStart: sel, SelEnd: sel, MarkStart: -1, MarkEnd: -1}
	return h
}

func newTestIMESeat(h platform.Handler) (*Platform, *window, *inputSeat, *[]uint32) {
	var ops []uint32
	p := &Platform{
		windows: make(map[uintptr]*window),
		client: &client{
			version: func(uintptr) uint32 { return 1 },
			marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, _ *uintptr) uintptr {
				ops = append(ops, op)
				return 0
			},
		},
	}
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	w := &window{p: p, surface: 42, handler: h, scale: 1}
	p.windows[w.surface] = w
	s := &inputSeat{input: p.input}
	s.textInputProxy = 9
	s.textWindow = w
	p.input.seats[1] = s
	return p, w, s, &ops
}

func TestIMEResetClearsStateBeforePreeditCallback(t *testing.T) {
	t.Run("reentrantSetTextInputPreserved", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 2)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
		*ops = nil
		s.batch = textInputBatch{preedit: "old"}
		s.preeditActive = true
		s.waitForDone = true

		var sawCleanState bool
		var reentered bool
		h.onPreedit = func() {
			if reentered {
				return
			}
			reentered = true
			sawCleanState = s.session == 0 && s.field == "" && s.batch == (textInputBatch{}) && s.sent == (textInputSnapshot{}) && !s.waitForDone
			h.session, h.id = 2, "b"
			w.SetTextInput(&platform.TextInput{Session: 2, ID: "b", CaretH: 16})
		}

		s.freezeUnboundWindow(w)

		if !sawCleanState {
			t.Fatal("freezeUnboundWindow dispatched Preedit before clearing seat state")
		}
		if s.session != 2 || s.field != "b" {
			t.Fatalf("freezeUnboundWindow clobbered reentrant field: got session=%d field=%q, want 2/%q", s.session, s.field, "b")
		}
		if !slices.Contains(*ops, 1) {
			t.Fatalf("reentrant SetTextInput did not enable new field: ops=%v", *ops)
		}
	})

	t.Run("reentrantFreezeDoesNotDoubleNotifyOrRecurse", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 0)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
		s.preeditActive = true
		*ops = nil

		preeditCalls := 0
		h.onPreedit = func() {
			preeditCalls++
			s.freezeUnboundWindow(w)
		}

		s.freezeUnboundWindow(w)

		if preeditCalls != 1 {
			t.Fatalf("Preedit called %d times, want 1", preeditCalls)
		}
		if len(*ops) != 0 {
			t.Fatalf("freezeUnboundWindow emitted unexpected wire ops: %v", *ops)
		}
	})
}

func TestIMESyncTextInputRevalidatesAfterCallbacks(t *testing.T) {
	mutations := []struct {
		name   string
		mutate func(*window, *inputSeat)
	}{
		{"windowClosed", func(w *window, _ *inputSeat) { w.closed = true }},
		{"windowHidden", func(w *window, _ *inputSeat) { w.hidden = true }},
		{"textWindowUnbound", func(_ *window, s *inputSeat) { s.textWindow = nil }},
		{"textInputCleared", func(w *window, _ *inputSeat) { w.textInput = platform.TextInput{}; w.hasTextInput = false }},
		{"textInputSecured", func(w *window, _ *inputSeat) {
			w.textInput = platform.TextInput{Session: 2, ID: "b", Secure: true}
			w.hasTextInput = true
		}},
		{"textInputChanged", func(w *window, _ *inputSeat) {
			w.textInput = platform.TextInput{Session: 3, ID: "c", CaretH: 16}
			w.hasTextInput = true
		}},
	}

	for _, point := range []string{"afterTextState", "afterTextRect"} {
		for _, m := range mutations {
			t.Run(point+"/"+m.name, func(t *testing.T) {
				h := newReentrantIMEHandler("hello", 0)
				_, w, s, ops := newTestIMESeat(h)
				h.session, h.id = 2, "b"
				next := &platform.TextInput{Session: 2, ID: "b", CaretH: 16}
				if point == "afterTextRect" {
					next.CaretH = 0 // Force textInputRectangle to query TextRectFor.
					h.onTextRect = func() { m.mutate(w, s) }
				} else {
					h.onTextState = func() { m.mutate(w, s) }
				}
				w.SetTextInput(next)
				if len(*ops) != 0 || s.session != 0 {
					t.Fatalf("%s/%s emitted protocol ops or set stale session: ops=%v session=%d", point, m.name, *ops, s.session)
				}
			})
		}
	}

	t.Run("afterTextState/reentrantSetTextInputSameSessionWins", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 0)
		_, w, s, ops := newTestIMESeat(h)
		h.session, h.id = 2, "b"

		reentered := false
		h.onTextState = func() {
			if reentered {
				return
			}
			reentered = true
			w.SetTextInput(&platform.TextInput{Session: 2, ID: "b", CaretX: 80, CaretY: 90, CaretH: 16})
		}
		w.SetTextInput(&platform.TextInput{Session: 2, ID: "b", CaretX: 10, CaretY: 20, CaretH: 16})
		enables := 0
		for _, op := range *ops {
			if op == 1 {
				enables++
			}
		}
		wantRect := [4]int32{80, 90, 1, 16}
		if !reentered || enables != 1 || s.sent.rect != wantRect {
			t.Fatalf("afterTextState same-session reentrant SetTextInput clobbered: reentered=%v enables=%d rect=%v", reentered, enables, s.sent.rect)
		}
	})
}

func TestIMELeaveMatchesSurfaceWithoutPlatformWindowLookup(t *testing.T) {
	h := newReentrantIMEHandler("hi", 0)
	p, w, s, ops := newTestIMESeat(h)
	w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
	s.preeditActive = true
	*ops = nil

	// Unrelated surface and zero surface must not clear the bound window.
	s.textInputEvent(1, []uintptr{0})
	s.textInputEvent(1, []uintptr{w.surface + 1})
	if s.textWindow != w || s.session != 1 {
		t.Fatalf("mismatched leave cleared binding: win=%v session=%d", s.textWindow, s.session)
	}

	// Remove w from p.windows before leave arrives; leave must still match s.textWindow.surface.
	delete(p.windows, w.surface)
	var preeditSawUnbound bool
	h.onPreedit = func() {
		preeditSawUnbound = s.textWindow == nil && s.session == 0
		// Reentrant SetTextInput during leave Preedit must not re-enable text-input.
		w.SetTextInput(&platform.TextInput{Session: 2, ID: "reenter", CaretH: 16})
	}

	s.textInputEvent(1, []uintptr{w.surface})

	if !preeditSawUnbound {
		t.Fatal("leave did not unbind textWindow and clear session before Preedit")
	}
	if s.textWindow != nil || s.session != 0 || len(*ops) != 0 {
		t.Fatalf("leave left stale state or emitted ops: win=%v session=%d ops=%v", s.textWindow, s.session, *ops)
	}
}

func TestIMEEnterIgnoresClosedTargets(t *testing.T) {
	t.Run("targetAlreadyClosed", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 0)
		p, w, s, ops := newTestIMESeat(h)
		s.textWindow = nil
		w.closed = true
		w.textInput = platform.TextInput{Session: 1, ID: "a", CaretH: 16}
		w.hasTextInput = true
		p.windows[w.surface] = w

		s.textInputEvent(0, []uintptr{w.surface})

		if s.textWindow != nil || s.session != 0 || len(*ops) != 0 {
			t.Fatalf("enter bound closed window: win=%v session=%d ops=%v", s.textWindow, s.session, *ops)
		}
	})

	t.Run("targetClosedDuringPrevPreedit", func(t *testing.T) {
		prevH := newReentrantIMEHandler("hi", 0)
		p, prevW, s, ops := newTestIMESeat(prevH)
		prevW.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
		s.preeditActive = true
		*ops = nil

		nextH := newReentrantIMEHandler("next", 0)
		nextH.session = 2
		nextW := &window{
			p:            p,
			surface:      99,
			handler:      nextH,
			scale:        1,
			textInput:    platform.TextInput{Session: 2, ID: "a", CaretH: 16},
			hasTextInput: true,
		}
		p.windows[nextW.surface] = nextW

		prevH.onPreedit = func() {
			nextW.closed = true
		}

		s.textInputEvent(0, []uintptr{nextW.surface})

		if s.textWindow != nil || s.session != 0 || len(*ops) != 0 {
			t.Fatalf("enter bound window closed during prev Preedit: win=%v session=%d ops=%v", s.textWindow, s.session, *ops)
		}
	})

	t.Run("zeroProxySkipsBinding", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 0)
		_, w, s, ops := newTestIMESeat(h)
		w.textInput = platform.TextInput{Session: 1, ID: "a", CaretH: 16}
		w.hasTextInput = true
		s.textInputProxy = 0

		s.textInputEvent(0, []uintptr{w.surface})

		if s.textWindow != nil || len(*ops) != 0 {
			t.Fatalf("enter with zero proxy bound window: win=%v ops=%v", s.textWindow, *ops)
		}
	})
}

func TestIMEApplyTextInputReentrancyGuards(t *testing.T) {
	t.Run("windowClosedInTextStateSkipsSync", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 1)
		h.doc.SelStart, h.doc.SelEnd = 1, 2
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
		*ops = nil
		h.events = nil

		h.onTextState = func() { w.closed = true }
		s.batch = textInputBatch{before: 1, after: 1, commit: "X"}
		s.applyTextInput(s.commits)

		if !slices.Equal(h.events, []string{`imecommit del=1,1 text="X"`}) || len(*ops) != 0 {
			t.Fatalf("closed window during TextStateFor still synced: events=%v ops=%v", h.events, *ops)
		}
	})

	t.Run("reentrantSameSessionSetTextInputInPreeditNotClobberedByOldSnapshot", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 3)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretX: 10, CaretY: 20, CaretH: 16})
		*ops = nil
		commitsBeforeBatch := s.commits

		reentered := false
		h.onPreedit = func() {
			if reentered {
				return
			}
			reentered = true
			w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretX: 80, CaretY: 90, CaretH: 16})
		}

		s.batch = textInputBatch{preedit: "拼", cursorBegin: 3, cursorEnd: 3}
		s.applyTextInput(commitsBeforeBatch)

		if !reentered {
			t.Fatal("test did not trigger reentrant SetTextInput inside replacement Preedit")
		}
		if s.commits != commitsBeforeBatch+1 {
			t.Fatalf("commits = %d, want %d (stale snapshot sent extra commit, ops=%v)", s.commits, commitsBeforeBatch+1, *ops)
		}
		wantRect := [4]int32{80, 90, 1, 16}
		if s.sent.rect != wantRect {
			t.Fatalf("sent.rect = %v, want %v", s.sent.rect, wantRect)
		}
	})

	t.Run("reentrantSameSessionSetTextInputInTextSnapshotSkipsStaleSend", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 3)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretX: 10, CaretY: 20, CaretH: 16})
		*ops = nil
		commitsBeforeBatch := s.commits

		reentered := false
		h.onTextState = func() {
			if reentered {
				return
			}
			reentered = true
			w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretX: 60, CaretY: 70, CaretH: 16})
		}

		s.batch = textInputBatch{commit: "X"}
		s.applyTextInput(commitsBeforeBatch)

		if s.commits != commitsBeforeBatch+1 {
			t.Fatalf("commits = %d, want %d (ops=%v)", s.commits, commitsBeforeBatch+1, *ops)
		}
		wantRect := [4]int32{60, 70, 1, 16}
		if s.sent.rect != wantRect {
			t.Fatalf("sent.rect = %v, want %v", s.sent.rect, wantRect)
		}
	})
}

type sessionIMEHandler struct {
	imeRecorder
	onTextState func()
}

func (h *sessionIMEHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState()
	}
	return h.imeRecorder.TextStateFor(session)
}

func TestWaylandAnonymousSessionAndD4676Semantics(t *testing.T) {
	var ops []uint32
	var causes []uint32
	p := &Platform{
		windows: make(map[uintptr]*window),
		client: &client{
			version: func(uintptr) uint32 { return 1 },
			marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, args *uintptr) uintptr {
				ops = append(ops, op)
				if op == 4 && args != nil {
					causes = append(causes, uint32(*args))
				}
				return 0
			},
		},
	}
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	h := &sessionIMEHandler{}
	h.session = 77
	h.doc = platform.TextState{Text: "hello", SelStart: 5, SelEnd: 5, MarkStart: -1, MarkEnd: -1}
	w := &window{p: p, surface: 42, handler: h, scale: 1}
	p.windows[w.surface] = w
	s := &inputSeat{input: p.input}
	s.textInputProxy, s.textWindow = 9, w
	p.input.seats[1] = s

	// 1. Anonymous field (Session > 0, ID == "") enables once and stays idempotent across frames;
	//    Session == 0 never falls back to ID.
	w.SetTextInput(&platform.TextInput{ID: "id-without-session", CaretX: 10, CaretY: 20, CaretH: 16})
	if s.session != 0 || s.commits != 0 {
		t.Fatalf("Session == 0 fell back to ID: session=%d commits=%d ops=%v", s.session, s.commits, ops)
	}
	anon := &platform.TextInput{Session: 77, ID: "", CaretX: 10, CaretY: 20, CaretH: 16}
	w.SetTextInput(anon)
	if s.session != 77 || s.commits != 1 {
		t.Fatalf("anonymous Session did not enable: session=%d commits=%d ops=%v", s.session, s.commits, ops)
	}
	for range 5 {
		w.SetTextInput(anon)
	}
	if s.commits != 1 {
		t.Fatalf("anonymous Session spammed commits: %d", s.commits)
	}
	// Updating AX ID under the same non-zero Session must not disrupt or recommit.
	w.SetTextInput(&platform.TextInput{Session: 77, ID: "ax-77", CaretX: 10, CaretY: 20, CaretH: 16})
	if s.session != 77 || s.commits != 1 {
		t.Fatalf("AX ID change disrupted same Session: session=%d commits=%d", s.session, s.commits)
	}

	// 2. Preedit with cursor_begin != cursor_end and hidden caret (-1, -1).
	s.batch = textInputBatch{preedit: "你好", cursorBegin: 0, cursorEnd: 3}
	s.applyTextInput(s.commits)
	s.batch = textInputBatch{preedit: "你好", cursorBegin: -1, cursorEnd: -1}
	s.applyTextInput(s.commits)
	if !slices.Equal(h.events, []string{`preedit "你好" 0-3`, `preedit "你好" none`}) {
		t.Fatalf("preedit events = %v", h.events)
	}

	// 3. Explicit ChangeCause maps to set_text_change_cause on surrounding updates.
	causes = nil
	h.doc.Text = "hello!"
	h.doc.SelStart, h.doc.SelEnd = 6, 6
	h.doc.MarkStart, h.doc.MarkEnd = -1, -1
	w.SetTextInput(&platform.TextInput{Session: 77, ID: "", CaretX: 10, CaretY: 20, CaretH: 16, ChangeCause: platform.TextChangeIME})
	h.doc.Text = "hello!!"
	h.doc.SelStart, h.doc.SelEnd = 7, 7
	w.SetTextInput(&platform.TextInput{Session: 77, ID: "", CaretX: 10, CaretY: 20, CaretH: 16, ChangeCause: platform.TextChangeExternal})
	if !slices.Equal(causes, []uint32{imeChangeInputMethod, imeChangeOther}) {
		t.Fatalf("causes = %v, want [%d %d]", causes, imeChangeInputMethod, imeChangeOther)
	}

	// 4. Switching Session silently issues FIFO disable+commit then enable+state+commit
	//    without echoing Preedit("") back into Handler, setting enabledAt = commits (D4679).
	s.batch = textInputBatch{preedit: "拼", cursorBegin: 3, cursorEnd: 3}
	s.applyTextInput(s.commits)
	h.events = nil
	ops = nil
	h.session = 78
	w.SetTextInput(&platform.TextInput{Session: 78, ID: "", CaretX: 10, CaretY: 20, CaretH: 16})
	if len(h.events) != 0 || !slices.Contains(ops, 2) || !slices.Contains(ops, 1) || s.session != 78 || s.enabledAt != s.commits {
		t.Fatalf("Session switch did not emit FIFO disable+enable: events=%v ops=%v session=%d enabledAt=%d commits=%d",
			h.events, ops, s.session, s.enabledAt, s.commits)
	}

	// 5. Consecutive atomic IMECommit(HasNextPreedit) followed by same-frame pure Preedit
	//    must not roll back surrounding_text to stale w.textInput.Text.
	h.doc = platform.TextState{Text: "old", SelStart: 3, SelEnd: 3, MarkStart: -1, MarkEnd: -1}
	w.SetTextInput(&platform.TextInput{Session: 78, ID: "", Text: "old", SelStart: 3, SelEnd: 3, CaretX: 10, CaretY: 20, CaretH: 16})
	s.batch = textInputBatch{commit: "NEW", preedit: "p1", cursorBegin: 2, cursorEnd: 2}
	s.applyTextInput(s.commits)
	if s.sent.surround.text != "oldNEW" {
		t.Fatalf("after atomic commit+nextPreedit: sent.surround=%+v, want oldNEW", s.sent.surround)
	}
	ops = nil
	s.batch = textInputBatch{preedit: "p12", cursorBegin: 3, cursorEnd: 3}
	s.applyTextInput(s.commits)
	if s.sent.surround.text != "oldNEW" || len(ops) != 0 {
		t.Fatalf("same-frame follow-up pure Preedit rolled back surrounding: sent=%+v ops=%v", s.sent.surround, ops)
	}

	// 6. Late commit carrying Session 78 is rejected by handler after active session moved to 88.
	h.events = nil
	h.session = 88
	s.batch = textInputBatch{commit: "stale"}
	s.applyTextInput(s.commits)
	if len(h.events) != 0 {
		t.Fatalf("late commit applied to wrong session: %v", h.events)
	}
}

func TestWaylandWaitForDoneSurroundingAndSilentEmptyDone(t *testing.T) {
	newSeat := func() (*window, *inputSeat, *sessionIMEHandler, *[]string) {
		var sentSurrounds []string
		p := &Platform{
			windows: make(map[uintptr]*window),
			client: &client{
				version: func(uintptr) uint32 { return 1 },
				marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, args *uintptr) uintptr {
					if op == 3 && args != nil {
						sentSurrounds = append(sentSurrounds, nativeString(*args))
					}
					return 0
				},
			},
		}
		p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
		h := &sessionIMEHandler{}
		h.session = 77
		h.doc = platform.TextState{Text: "old", SelStart: 3, SelEnd: 3, MarkStart: -1, MarkEnd: -1}
		w := &window{p: p, surface: 42, handler: h, scale: 1}
		p.windows[w.surface] = w
		s := &inputSeat{input: p.input}
		s.textInputProxy, s.textWindow = 9, w
		p.input.seats[1] = s
		return w, s, h, &sentSurrounds
	}

	t.Run("waitForDoneDeferredCommitThenPurePreedit", func(t *testing.T) {
		w, s, _, surrounds := newSeat()
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 10, CaretH: 16})
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 20, CaretH: 16})
		if s.commits != 2 {
			t.Fatalf("commits = %d, want 2", s.commits)
		}
		*surrounds = nil
		s.batch = textInputBatch{commit: "X", preedit: "p", cursorBegin: 1, cursorEnd: 1}
		s.applyTextInput(1)
		if !s.waitForDone || len(*surrounds) != 0 {
			t.Fatalf("stale serial did not defer: waitForDone=%v surrounds=%v", s.waitForDone, *surrounds)
		}
		s.batch = textInputBatch{preedit: "pp", cursorBegin: 2, cursorEnd: 2}
		s.applyTextInput(2)
		if s.sent.surround.text != "oldX" || !slices.Equal(*surrounds, []string{"oldX"}) {
			t.Fatalf("deferred commit surrounding lost: sent=%+v surrounds=%v", s.sent.surround, *surrounds)
		}
	})

	t.Run("waitForDoneNewSetTextInputThenPurePreedit", func(t *testing.T) {
		w, s, _, surrounds := newSeat()
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 10, CaretH: 16})
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 20, CaretH: 16})
		*surrounds = nil
		s.batch = textInputBatch{commit: "X", preedit: "p", cursorBegin: 1, cursorEnd: 1}
		s.applyTextInput(1)
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "oldNEW", SelStart: 6, SelEnd: 6, CaretX: 20, CaretH: 16})
		if len(*surrounds) != 0 {
			t.Fatalf("SetTextInput sent during waitForDone: surrounds=%v", *surrounds)
		}
		s.batch = textInputBatch{preedit: "pp", cursorBegin: 2, cursorEnd: 2}
		s.applyTextInput(2)
		if s.sent.surround.text != "oldNEW" || !slices.Equal(*surrounds, []string{"oldNEW"}) {
			t.Fatalf("newer SetTextInput surrounding overwritten: sent=%+v surrounds=%v", s.sent.surround, *surrounds)
		}
	})

	t.Run("sessionSwitchThenEmptyDoneSilent", func(t *testing.T) {
		w, s, h, _ := newSeat()
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretH: 16})
		s.batch = textInputBatch{preedit: "拼", cursorBegin: 3, cursorEnd: 3}
		s.applyTextInput(s.commits)
		h.events = nil
		h.session = 78
		w.SetTextInput(&platform.TextInput{Session: 78, Text: "old", SelStart: 3, SelEnd: 3, CaretH: 16})
		s.batch = textInputBatch{}
		s.applyTextInput(s.commits)
		if len(h.events) != 0 || s.session != 78 {
			t.Fatalf("empty done after session switch echoed Preedit: events=%v session=%d", h.events, s.session)
		}
	})
}

func TestWaylandLeaveFIFOSwitchEnabledAtAndRecoveries(t *testing.T) {
	t.Run("leaveDuringWaitForDoneEmitsZeroWireOpsAndLeaveEnterDropsOldSerial", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 5)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
		oldCommit := s.commits
		s.preeditActive = true
		s.waitForDone = true
		winRevBefore := w.textWindowRev
		seatRevBefore := s.seatTargetRev
		*ops = nil

		// leave must only freeze local seat state and NEVER emit wire disable+commit.
		s.textInputEvent(1, []uintptr{w.surface})
		if len(*ops) != 0 {
			t.Fatalf("leave emitted wire ops %v, want 0", *ops)
		}
		if w.textWindowRev != winRevBefore {
			t.Fatalf("leave mutated window.textWindowRev: %d -> %d", winRevBefore, w.textWindowRev)
		}
		if s.seatTargetRev <= seatRevBefore || s.textWindow != nil || s.session != 0 || s.waitForDone {
			t.Fatalf("leave did not freeze local seat state: seatRev=%d->%d win=%v sess=%d wait=%v",
				seatRevBefore, s.seatTargetRev, s.textWindow, s.session, s.waitForDone)
		}
		if !slices.Equal(h.events, []string{`preedit "" 0`}) {
			t.Fatalf("leave Preedit clear = %v", h.events)
		}

		// Re-entering surface emits enable+state+commit with enabledAt = commits;
		// stale serial from before leave is dropped (30c617 P1-1 case 1).
		h.events = nil
		s.textInputEvent(0, []uintptr{w.surface})
		if s.session != 1 || s.enabledAt != s.commits || s.enabledAt <= oldCommit {
			t.Fatalf("leave->enter did not advance enabledAt: sess=%d enabledAt=%d commits=%d old=%d",
				s.session, s.enabledAt, s.commits, oldCommit)
		}
		s.batch = textInputBatch{commit: "STALE"}
		s.applyTextInput(oldCommit)
		if len(h.events) != 0 {
			t.Fatalf("leave->enter failed to drop pre-leave serial: events=%v", h.events)
		}
	})

	t.Run("sameCycleMismatchSerialAppliesAndDirectSwitchDropsPreDisableSerial", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 5)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, CaretX: 10, CaretH: 16})
		firstEnableAt := s.enabledAt
		// Update commit within same active cycle must NOT advance enabledAt.
		w.SetTextInput(&platform.TextInput{Session: 1, CaretX: 20, CaretH: 16})
		if s.enabledAt != firstEnableAt || s.commits != firstEnableAt+1 {
			t.Fatalf("update commit mutated enabledAt: enabledAt=%d first=%d commits=%d", s.enabledAt, firstEnableAt, s.commits)
		}
		// Mismatched serial >= enabledAt still applies and sets waitForDone (30c617 P1-1 case 2).
		s.batch = textInputBatch{commit: "OK"}
		s.applyTextInput(firstEnableAt)
		if !s.waitForDone || !slices.Equal(h.events, []string{`imecommit del=0,0 text="OK"`}) {
			t.Fatalf("same-cycle mismatch serial did not apply/waitForDone: wait=%v events=%v", s.waitForDone, h.events)
		}

		// Direct A->B switch under waitForDone issues FIFO disable+commit then enable+state+commit,
		// sets enabledAt = new enable commit, clears waitForDone, and drops pre-disable serials (case 3).
		*ops = nil
		h.events = nil
		h.session = 2
		w.SetTextInput(&platform.TextInput{Session: 2, CaretX: 10, CaretH: 16})
		if s.session != 2 || s.waitForDone || s.enabledAt != s.commits {
			t.Fatalf("direct A->B FIFO switch state wrong: sess=%d wait=%v enabledAt=%d commits=%d ops=%v",
				s.session, s.waitForDone, s.enabledAt, s.commits, *ops)
		}
		// Must see disable(2)+commit(7) before enable(1)+...+commit(7).
		if len(*ops) < 4 || (*ops)[0] != 2 || (*ops)[1] != 7 || (*ops)[2] != 1 {
			t.Fatalf("direct A->B did not emit FIFO disable+commit then enable: ops=%v", *ops)
		}
		// Serial from disable commit (enabledAt-1) is dropped; matching enable serial applies.
		s.batch = textInputBatch{commit: "OLD"}
		s.applyTextInput(s.enabledAt - 1)
		if len(h.events) != 0 {
			t.Fatalf("direct A->B accepted pre-enable serial: events=%v", h.events)
		}
		s.batch = textInputBatch{commit: "NEW"}
		s.applyTextInput(s.enabledAt)
		if !slices.Equal(h.events, []string{`imecommit del=0,0 text="NEW"`}) {
			t.Fatalf("direct A->B rejected live enable serial: events=%v", h.events)
		}
	})

	t.Run("transientKeyboardLeaveDoesNotDropTextInputAndReversedCaretRectUsesSelStart", func(t *testing.T) {
		h := newReentrantIMEHandler("abcdef", 1)
		h.doc.SelStart, h.doc.SelEnd, h.doc.SelectionReversed = 1, 4, true
		var queriedStart, queriedEnd int
		h.onTextRect = func() {}
		rectSpy := &rectOffsetRecorder{reentrantIMEHandler: h, onRect: func(start, end int) {
			queriedStart, queriedEnd = start, end
		}}
		_, w, s, _ := newTestIMESeat(rectSpy)
		s.keyboard = 1
		s.focused = nil // transient wl_keyboard.leave while text-input remains entered
		w.SetTextInput(&platform.TextInput{Session: 1, CaretH: 0})
		if queriedStart != 1 || queriedEnd != 1 {
			t.Fatalf("SelectionReversed caret rect queried (%d,%d), want SelStart (1,1)", queriedStart, queriedEnd)
		}
		s.batch = textInputBatch{commit: "Z"}
		s.applyTextInput(s.commits)
		if !slices.Equal(h.events, []string{`imecommit del=0,0 text="Z"`}) {
			t.Fatalf("transient wl_keyboard.leave dropped text-input commit: events=%v", h.events)
		}
	})

	t.Run("hideActivateDeferredUnmapReenablesTextInputAndZeroPreeditStaysSilent", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 5)
		p, w, s, _ := newTestIMESeat(h)
		var imeOps []uint32
		p.client.marshal = func(proxy uintptr, op uint32, _ *wlInterface, _, _ uint32, _ *uintptr) uintptr {
			if proxy == s.textInputProxy {
				imeOps = append(imeOps, op)
			}
			return 0
		}
		w.hasBuffer, w.initialSent, w.inFlightPresents = true, true, 1
		w.SetTextInput(&platform.TextInput{Session: 1, CaretX: 10, CaretH: 16})
		// inFlightPresents > 0 makes Hide defer unmap (unmapDeferred=true) while retiring IME.
		imeOps = nil
		h.events = nil
		w.Hide()
		if !w.unmapDeferred || len(h.events) != 0 || s.session != 0 || !slices.Equal(imeOps, []uint32{2, 7}) {
			t.Fatalf("Hide without active preedit wrong: deferred=%v events=%v sess=%d imeOps=%v", w.unmapDeferred, h.events, s.session, imeOps)
		}
		// Activate cancels deferred unmap and re-enables text-input with enabledAt = commits.
		imeOps = nil
		w.Activate()
		if w.unmapDeferred || s.session != 1 || s.enabledAt != s.commits || !slices.Contains(imeOps, 1) {
			t.Fatalf("Activate after deferred Hide did not re-enable text-input: deferred=%v sess=%d enabledAt=%d commits=%d imeOps=%v",
				w.unmapDeferred, s.session, s.enabledAt, s.commits, imeOps)
		}
	})

	t.Run("multiSeatIsolationAndAXIDOnlyUpdate", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 5)
		p, w, s1, ops := newTestIMESeat(h)
		s2 := &inputSeat{input: p.input}
		s2.textInputProxy, s2.textWindow = 10, w
		p.input.seats[2] = s2

		w.SetTextInput(&platform.TextInput{Session: 1, ID: "ax-1", CaretX: 10, CaretH: 16})
		if s1.session != 1 || s2.session != 1 {
			t.Fatalf("both seats should bind Session 1: s1=%d s2=%d", s1.session, s2.session)
		}
		winRev := w.textWindowRev
		s1Rev, s2Rev := s1.seatTargetRev, s2.seatTargetRev
		*ops = nil

		// AX-ID-only update under same Session does not bump textWindowRev or emit ops.
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "ax-2", CaretX: 10, CaretH: 16})
		if w.textWindowRev != winRev || s1.seatTargetRev != s1Rev || s2.seatTargetRev != s2Rev || len(*ops) != 0 || s1.field != "ax-2" || s2.field != "ax-2" {
			t.Fatalf("ID-only update mutated revisions or sent ops: winRev=%d->%d ops=%v f1=%q f2=%q",
				winRev, w.textWindowRev, *ops, s1.field, s2.field)
		}

		// External TextState change with identical TextInput still syncs surrounding_text.
		h.doc.Text = "hello-ext"
		h.doc.SelStart, h.doc.SelEnd = len(h.doc.Text), len(h.doc.Text)
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "ax-2", CaretX: 10, CaretH: 16})
		if s1.sent.surround.text != "hello-ext" || s2.sent.surround.text != "hello-ext" {
			t.Fatalf("external doc update dropped by fast path: s1=%q s2=%q", s1.sent.surround.text, s2.sent.surround.text)
		}

		// Seat 1 leaving must not mutate window.textWindowRev or Seat 2's seatTargetRev/session.
		winRev = w.textWindowRev
		*ops = nil
		s1.textInputEvent(1, []uintptr{w.surface})
		if w.textWindowRev != winRev || s2.seatTargetRev != s2Rev || s2.session != 1 || len(*ops) != 0 {
			t.Fatalf("seat1 leave polluted window or seat2: winRev=%d->%d s2Rev=%d->%d s2Sess=%d ops=%v",
				winRev, w.textWindowRev, s2Rev, s2.seatTargetRev, s2.session, *ops)
		}

		// Seat 2 continues receiving IME commits independently.
		h.events = nil
		s2.batch = textInputBatch{commit: "OK"}
		s2.applyTextInput(s2.commits)
		if !slices.Equal(h.events, []string{`imecommit del=0,0 text="OK"`}) {
			t.Fatalf("seat2 commit affected by seat1 leave: events=%v", h.events)
		}
	})

	t.Run("textInputEventIgnoresWhenInputStopped", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 5)
		p, w, s, _ := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{Session: 1, CaretH: 16})
		p.advanceLifecycle(lifecycleShuttingDown)
		h.events = nil
		s.batch = textInputBatch{commit: "DROP"}
		s.textInputEvent(5, []uintptr{uintptr(s.commits)})
		if len(h.events) != 0 {
			t.Fatalf("textInputEvent ran while shutting down: events=%v", h.events)
		}
	})
}

type rectOffsetRecorder struct {
	*reentrantIMEHandler
	onRect func(start, end int)
}

func (r *rectOffsetRecorder) TextRectFor(session uint64, start, end int) (float32, float32, float32, float32, bool) {
	if r.onRect != nil {
		r.onRect(start, end)
	}
	return r.reentrantIMEHandler.TextRectFor(session, start, end)
}

func TestWaylandR3CauseSequenceAndMatchesReentrancy(t *testing.T) {
	newSeat := func() (*window, *inputSeat, *sessionIMEHandler, *[]string, *[]uint32) {
		var sentSurrounds []string
		var sentCauses []uint32
		p := &Platform{
			windows: make(map[uintptr]*window),
			client: &client{
				version: func(uintptr) uint32 { return 1 },
				marshal: func(_ uintptr, op uint32, _ *wlInterface, _, _ uint32, args *uintptr) uintptr {
					switch op {
					case 3:
						if args != nil {
							sentSurrounds = append(sentSurrounds, nativeString(*args))
						}
					case 4:
						if args != nil {
							sentCauses = append(sentCauses, uint32(*args))
						}
					}
					return 0
				},
			},
		}
		p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
		h := &sessionIMEHandler{}
		h.session = 77
		h.doc = platform.TextState{Text: "old", SelStart: 3, SelEnd: 3, MarkStart: -1, MarkEnd: -1}
		w := &window{p: p, surface: 42, handler: h, scale: 1}
		p.windows[w.surface] = w
		s := &inputSeat{input: p.input}
		s.textInputProxy, s.textWindow = 9, w
		p.input.seats[1] = s
		return w, s, h, &sentSurrounds, &sentCauses
	}

	t.Run("deferredCausePreservedAndAlwaysCleared", func(t *testing.T) {
		w, s, _, surrounds, causes := newSeat()
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 10, CaretH: 16, ChangeCause: platform.TextChangeExternal})
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 20, CaretH: 16, ChangeCause: platform.TextChangeExternal})
		*surrounds, *causes = nil, nil
		s.batch = textInputBatch{commit: "X", preedit: "p", cursorBegin: 1, cursorEnd: 1}
		s.applyTextInput(1)
		s.batch = textInputBatch{preedit: "pp", cursorBegin: 2, cursorEnd: 2}
		s.applyTextInput(2)
		if !slices.Equal(*surrounds, []string{"oldX"}) || !slices.Equal(*causes, []uint32{imeChangeInputMethod}) || s.cause != imeChangeOther {
			t.Fatalf("deferred cause mismatch: surrounds=%v causes=%v remCause=%d", *surrounds, *causes, s.cause)
		}

		w.SetTextInput(&platform.TextInput{Session: 77, Text: "oldX", SelStart: 4, SelEnd: 4, CaretX: 30, CaretH: 16})
		staleSerial := s.commits - 1
		s.batch = textInputBatch{commit: "Y", preedit: "q", cursorBegin: 1, cursorEnd: 1}
		s.applyTextInput(staleSerial)
		if s.cause != imeChangeInputMethod {
			t.Fatalf("expected deferred imeChangeInputMethod, got %d", s.cause)
		}
		w.SetTextInput(&platform.TextInput{Session: 77, Text: "oldX", SelStart: 4, SelEnd: 4, CaretX: 30, CaretH: 16})
		s.batch = textInputBatch{preedit: "qq", cursorBegin: 2, cursorEnd: 2}
		s.applyTextInput(s.commits)
		if s.cause != imeChangeOther {
			t.Fatalf("s.cause leaked after no-op sendTextInput: got %d, want %d", s.cause, imeChangeOther)
		}
	})

	t.Run("textInputSeqPointerReuseAndTextStateReentrancy", func(t *testing.T) {
		w, s, h, surrounds, _ := newSeat()
		ti := &platform.TextInput{Session: 77, Text: "old", SelStart: 3, SelEnd: 3, CaretX: 10, CaretH: 16}
		w.SetTextInput(ti)
		ti.CaretX = 20
		w.SetTextInput(ti)
		*surrounds = nil

		reentered := false
		h.onTextState = func() {
			if reentered {
				return
			}
			reentered = true
			ti.Text = "oldNEW"
			ti.SelStart, ti.SelEnd = 6, 6
			w.SetTextInput(ti)
		}
		s.batch = textInputBatch{commit: "X", preedit: "p", cursorBegin: 1, cursorEnd: 1}
		s.applyTextInput(1)
		h.onTextState = nil
		if !reentered || s.pendingSurround.valid {
			t.Fatalf("stale snapshot survived TextState reentrancy: reentered=%v pending=%+v", reentered, s.pendingSurround)
		}
		s.batch = textInputBatch{preedit: "pp", cursorBegin: 2, cursorEnd: 2}
		s.applyTextInput(2)
		if s.sent.surround.text != "oldNEW" || !slices.Equal(*surrounds, []string{"oldNEW"}) {
			t.Fatalf("pointer-reused newer TextInput missed: sent=%+v surrounds=%v", s.sent.surround, *surrounds)
		}
	})
}

type hideFocusIMEHandler struct {
	*reentrantIMEHandler
	w *window
}

func (h *hideFocusIMEHandler) TextInputFocused(id string) bool {
	if h.w == nil || h.w.closed || h.w.hidden {
		return false
	}
	return h.id == id
}

func TestIMEHideSurfaceReentrancy(t *testing.T) {
	newHideFixture := func(t *testing.T) (*window, *inputSeat, *reentrantIMEHandler, *[][2]uintptr) {
		t.Helper()
		var calls [][2]uintptr
		base := newReentrantIMEHandler("hi", 2)
		h := &hideFocusIMEHandler{reentrantIMEHandler: base}
		p := &Platform{
			windows:        make(map[uintptr]*window),
			proxies:        make(map[uintptr]struct{}),
			tokens:         make(map[uintptr]uintptr),
			feedbackTokens: make(map[uintptr]uintptr),
			client: &client{
				version: func(uintptr) uint32 { return 1 },
				marshal: func(proxy uintptr, op uint32, _ *wlInterface, _, _ uint32, _ *uintptr) uintptr {
					calls = append(calls, [2]uintptr{proxy, uintptr(op)})
					return 0
				},
			},
		}
		p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
		w := &window{
			p:           p,
			surface:     42,
			xdg:         43,
			top:         44,
			hasBuffer:   true,
			initialSent: true,
			handler:     h,
			scale:       1,
			feedback:    make(map[uintptr]bool),
		}
		h.w = w
		p.windows[w.surface] = w
		s := &inputSeat{input: p.input}
		s.textInputProxy = 9
		s.textWindow = w
		p.input.seats[1] = s
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", CaretH: 16})
		s.preeditActive = true
		calls = nil
		base.events = nil
		return w, s, base, &calls
	}

	t.Run("preeditReentrantSetTextInputDoesNotReenable", func(t *testing.T) {
		w, s, h, calls := newHideFixture(t)
		var sawHiddenInPreedit bool
		h.onPreedit = func() {
			sawHiddenInPreedit = w.hidden
			w.SetTextInput(&platform.TextInput{Session: 2, ID: "reenter", CaretH: 16})
		}

		w.hideSurface()

		if !sawHiddenInPreedit {
			t.Fatal("w.hidden was false during hideSurface Preedit callback")
		}
		if !slices.Equal(h.events, []string{`preedit "" 0`}) {
			t.Fatalf("events = %v, want single final preedit clear", h.events)
		}
		if s.textWindow != w || s.session != 0 {
			t.Fatalf("post-hide seat state: textWindow=%v session=%d", s.textWindow, s.session)
		}
		for _, c := range *calls {
			if c[0] == s.textInputProxy && c[1] == 1 {
				t.Fatalf("hideSurface re-enabled text-input after Preedit reentrancy: calls=%v", *calls)
			}
		}
		if !slices.Equal(h.visChanges, []bool{false}) {
			t.Fatalf("VisibilityChanged = %v, want [false]", h.visChanges)
		}
	})

	t.Run("preeditReentrantCloseStopsUnmapAndVisibilityCallback", func(t *testing.T) {
		w, _, h, calls := newHideFixture(t)
		rel := w.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil")
		}
		defer rel()

		h.onPreedit = func() {
			w.Close()
		}

		w.hideSurface()

		if !w.closed || h.closedCalls != 1 {
			t.Fatalf("reentrant Close did not run: closed=%v closedCalls=%d", w.closed, h.closedCalls)
		}
		if len(h.visChanges) != 0 {
			t.Fatalf("hideSurface delivered VisibilityChanged after Close: %v", h.visChanges)
		}
		for _, c := range *calls {
			if c[0] == w.surface {
				t.Fatalf("hideSurface issued surface unmap call after Close: calls=%v", *calls)
			}
		}
	})
}
