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

func TestIMEMarkedSelectionDirection(t *testing.T) {
	value := &platform.TextInput{ID: "a", Text: "a中z", SelStart: 1, SelEnd: 4, CaretH: 16}
	h := &imeRecorder{doc: platform.TextState{Text: "axz", SelStart: 2, SelEnd: 2, MarkStart: 1, MarkEnd: 2}}
	w := &window{handler: h}
	for _, reversed := range []bool{false, true} {
		h.doc.SelectionReversed = reversed
		got := textSnapshot(w, value).surround
		want := surroundingText{value.Text, 4, 1, true}
		if reversed {
			want.cursor, want.anchor = 1, 4
		}
		if got != want {
			t.Fatalf("reversed=%v: got %+v, want %+v", reversed, got, want)
		}
	}
}

type imeRecorder struct {
	platform.Handler
	id     string
	doc    platform.TextState
	events []string
	after  func()
}

type changingIMEFocus struct {
	imeRecorder
	onClear func()
}

func (h *changingIMEFocus) TextInputFocused(id string) bool { return h.id == id }
func (h *changingIMEFocus) Preedit(text string, caret int) {
	h.imeRecorder.Preedit(text, caret)
	if text == "" {
		h.onClear()
	}
}

func TestIMEFocusChangeWithinBatch(t *testing.T) {
	for _, reenable := range []bool{false, true} {
		h := &changingIMEFocus{imeRecorder: imeRecorder{id: "web"}}
		w := &window{handler: h, textInput: &platform.TextInput{ID: "web"}}
		s := &inputSeat{seatTextInput: seatTextInput{textWindow: w, field: "web", enabledAt: 1, commits: 1}}
		h.onClear = func() {
			if reenable {
				s.enabledAt, s.commits = 3, 3
			} else {
				h.id = "editor"
			}
		}
		s.batch = textInputBatch{commit: "old", preedit: "next"}
		s.applyTextInput(1)
		if !slices.Equal(h.events, []string{`preedit "" 0`}) || s.batch != (textInputBatch{}) {
			t.Fatalf("reenable=%v: stale batch reached new field: %v", reenable, h.events)
		}
	}
}

func (h *imeRecorder) TextState() (platform.TextState, bool) { return h.doc, true }
func (h *imeRecorder) TextLines(id string) (platform.AccessibleText, bool) {
	return platform.AccessibleText{ID: h.id, Text: h.doc.Text, Caret: h.doc.SelEnd, Anchor: h.doc.SelStart}, id == h.id
}
func (h *imeRecorder) record(event string) {
	h.events = append(h.events, event)
	if h.after != nil {
		h.after()
	}
}
func (h *imeRecorder) Preedit(text string, caret int) {
	h.record(fmt.Sprintf("preedit %q %d", text, caret))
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
	want := []string{`preedit "" 0`, `replace 0 3 "b"`, `select 0 1`, `text "X"`, `preedit "y" 1`}
	for i, step := range want {
		t.Run(step, func(t *testing.T) {
			h := &imeRecorder{id: "a", doc: platform.TextState{Text: "abc", SelStart: 1, SelEnd: 2, MarkStart: -1, MarkEnd: -1}}
			p := &Platform{client: &client{
				version: func(uintptr) uint32 { return 1 },
				marshal: func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr {
					t.Fatal("synchronized an obsolete input batch")
					return 0
				},
			}}
			w := &window{p: p, handler: h, textInput: &platform.TextInput{ID: "a", CaretH: 16}}
			s := &inputSeat{input: &input{p: p}, focused: w, keyboard: 1}
			s.textWindow, s.field, s.enabledAt, s.commits = w, "a", 1, 1
			s.sent.surround = trimSurrounding("abc", 2, 1)
			s.batch = textInputBatch{before: 1, after: 1, commit: "X", preedit: "y", caret: 1}
			h.after = func() {
				if len(h.events) != i+1 {
					return
				}
				switch i {
				case 0:
					s.focused = nil
				case 1:
					h.id = "b" // Live focus changed before the next frame.
				case 2:
					w.closed = true
				case 3:
					w.textInput.Secure = true
				case 4:
					s.enabledAt++ // The same field was enabled again.
				}
			}
			s.applyTextInput(1)
			if !slices.Equal(h.events, want[:i+1]) || s.batch != (textInputBatch{}) || s.commits != 1 {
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
	h := &imeRecorder{id: "a", doc: platform.TextState{Text: "aé中b", SelStart: 6, SelEnd: 6, MarkStart: -1, MarkEnd: -1}}
	w := &window{p: p, handler: h, scale: 1.5}
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	s := &inputSeat{input: p.input}
	s.textInputProxy, s.textWindow = 9, w
	p.input.seats[1] = s
	a := &platform.TextInput{ID: "a", Multiline: true, CaretX: 10.25, CaretY: 38, CaretH: 16}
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
	s.batch = textInputBatch{commit: "X", preedit: "拼", caret: -1, before: 2, after: 1}
	s.applyTextInput(1)
	want := []string{`preedit "" 0`, `replace 3 7 ""`, `text "X"`, `preedit "拼" 3`}
	if !slices.Equal(h.events, want) || h.doc.Text != "aéX" || s.commits != 2 ||
		!slices.Equal(changes, []uint32{imeChangeOther, imeChangeInputMethod}) {
		t.Fatalf("handler events %v, document %q commits %d causes %v", h.events, h.doc.Text, s.commits, changes)
	}
	s.batch = textInputBatch{commit: "Y"}
	s.applyTextInput(1)
	if h.doc.Text != "aéXY" || s.commits != 2 {
		t.Fatal("same-field stale serial should apply edits and defer synchronization")
	}
	s.applyTextInput(2)
	if s.commits != 3 || s.sent.surround.text != "aéXY" {
		t.Fatal("matching serial should synchronize the deferred state")
	}
	// A click may change the current field before ui presents its next frame.
	h.id, h.events = "b", nil
	s.batch = textInputBatch{commit: "stale"}
	s.applyTextInput(3)
	if len(h.events) != 0 {
		t.Fatalf("late event reached a new focused field: %v", h.events)
	}
	w.SetTextInput(&platform.TextInput{ID: "b", CaretH: 16})
	serial := s.commits
	s.batch = textInputBatch{commit: "stale"}
	s.applyTextInput(serial - 1)
	if len(h.events) != 0 {
		t.Fatalf("late event of a disabled generation got through: %v", h.events)
	}
	w.SetTextInput(&platform.TextInput{ID: "password", Secure: true})
	if s.field != "" || !slices.Equal(ops[len(ops)-2:], []uint32{2, 7}) {
		t.Fatal("a secure field must disable text-input")
	}
}

type reentrantIMEHandler struct {
	imeRecorder
	onPreedit   func()
	onTextState func()
	onTextLines func()
	onTextRect  func()
	closedCalls int
	visChanges  []bool
}

func (h *reentrantIMEHandler) Preedit(text string, caret int) {
	h.imeRecorder.Preedit(text, caret)
	if h.onPreedit != nil {
		h.onPreedit()
	}
}

func (h *reentrantIMEHandler) TextState() (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState()
	}
	return h.imeRecorder.TextState()
}

func (h *reentrantIMEHandler) TextLines(id string) (platform.AccessibleText, bool) {
	if h.onTextLines != nil {
		h.onTextLines()
	}
	return h.imeRecorder.TextLines(id)
}

func (h *reentrantIMEHandler) TextRect(start, end int) (float32, float32, float32, float32, bool) {
	if h.onTextRect != nil {
		h.onTextRect()
	}
	return 0, 0, 1, 16, true
}

func (h *reentrantIMEHandler) Closed() { h.closedCalls++ }

func (h *reentrantIMEHandler) VisibilityChanged(visible bool) {
	h.visChanges = append(h.visChanges, visible)
}

func newReentrantIMEHandler(text string, sel int) *reentrantIMEHandler {
	h := &reentrantIMEHandler{}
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
		w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		*ops = nil
		s.batch = textInputBatch{preedit: "old"}
		s.waitForDone = true

		var sawCleanState bool
		var reentered bool
		h.onPreedit = func() {
			if reentered {
				return
			}
			reentered = true
			sawCleanState = s.field == "" && s.batch == (textInputBatch{}) && s.sent == (textInputSnapshot{}) && !s.waitForDone
			h.id = "b"
			w.SetTextInput(&platform.TextInput{ID: "b", CaretH: 16})
		}

		s.resetTextInput(true)

		if !sawCleanState {
			t.Fatal("resetTextInput dispatched Preedit before clearing seat state")
		}
		if s.field != "b" {
			t.Fatalf("resetTextInput clobbered reentrant field: got %q, want %q", s.field, "b")
		}
		if !slices.Contains(*ops, 1) {
			t.Fatalf("reentrant SetTextInput did not enable new field: ops=%v", *ops)
		}
	})

	t.Run("reentrantResetDoesNotDoubleDisableOrRecurse", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 0)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		*ops = nil

		preeditCalls := 0
		h.onPreedit = func() {
			preeditCalls++
			s.resetTextInput(true)
		}

		s.resetTextInput(true)

		if preeditCalls != 1 {
			t.Fatalf("Preedit called %d times, want 1", preeditCalls)
		}
		if !slices.Equal(*ops, []uint32{2, 7}) {
			t.Fatalf("ops = %v, want single [disable commit]", *ops)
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
		{"textInputCleared", func(w *window, _ *inputSeat) { w.textInput = nil }},
		{"textInputSecured", func(w *window, _ *inputSeat) { w.textInput = &platform.TextInput{ID: "b", Secure: true} }},
		{"textInputChanged", func(w *window, _ *inputSeat) { w.textInput = &platform.TextInput{ID: "c", CaretH: 16} }},
	}

	for _, point := range []string{"afterResetPreedit", "afterTextState", "afterTextRect"} {
		for _, m := range mutations {
			t.Run(point+"/"+m.name, func(t *testing.T) {
				h := newReentrantIMEHandler("hello", 0)
				_, w, s, ops := newTestIMESeat(h)
				if point == "afterResetPreedit" {
					w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
					*ops = nil
					h.onPreedit = func() { m.mutate(w, s) }
					w.SetTextInput(&platform.TextInput{ID: "b", CaretH: 16})
					// Only the initial disable+commit for field "a" may have been sent; no enable (op 1).
					if slices.Contains(*ops, 1) || s.field != "" {
						t.Fatalf("%s/%s emitted enable or set stale field: ops=%v field=%q", point, m.name, *ops, s.field)
					}
					return
				}

				h.id = "b"
				next := &platform.TextInput{ID: "b", CaretH: 16}
				if point == "afterTextRect" {
					next.CaretH = 0 // Force textInputRectangle to query handler.TextRect.
					h.onTextRect = func() { m.mutate(w, s) }
				} else {
					h.onTextState = func() { m.mutate(w, s) }
				}
				w.SetTextInput(next)
				if len(*ops) != 0 || s.field != "" {
					t.Fatalf("%s/%s emitted protocol ops or set stale field: ops=%v field=%q", point, m.name, *ops, s.field)
				}
			})
		}
	}

	t.Run("afterResetPreedit/reentrantSetTextInputWins", func(t *testing.T) {
		h := newReentrantIMEHandler("hello", 0)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		*ops = nil

		reentered := false
		h.onPreedit = func() {
			if reentered {
				return
			}
			reentered = true
			h.id = "c"
			w.SetTextInput(&platform.TextInput{ID: "c", CaretH: 16})
		}
		w.SetTextInput(&platform.TextInput{ID: "b", CaretH: 16})
		enables := 0
		for _, op := range *ops {
			if op == 1 {
				enables++
			}
		}
		if s.field != "c" || enables != 1 {
			t.Fatalf("reentrant SetTextInput during switch: field=%q enables=%d ops=%v", s.field, enables, *ops)
		}
	})
}

func TestIMELeaveMatchesSurfaceWithoutPlatformWindowLookup(t *testing.T) {
	h := newReentrantIMEHandler("hi", 0)
	p, w, s, ops := newTestIMESeat(h)
	w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
	*ops = nil

	// Unrelated surface and zero surface must not clear the bound window.
	s.textInputEvent(1, []uintptr{0})
	s.textInputEvent(1, []uintptr{w.surface + 1})
	if s.textWindow != w || s.field != "a" {
		t.Fatalf("mismatched leave cleared binding: win=%v field=%q", s.textWindow, s.field)
	}

	// Remove w from p.windows before leave arrives; leave must still match s.textWindow.surface.
	delete(p.windows, w.surface)
	var preeditSawUnbound bool
	h.onPreedit = func() {
		preeditSawUnbound = s.textWindow == nil && s.field == ""
		// Reentrant SetTextInput during leave Preedit must not re-enable text-input.
		w.SetTextInput(&platform.TextInput{ID: "reenter", CaretH: 16})
	}

	s.textInputEvent(1, []uintptr{w.surface})

	if !preeditSawUnbound {
		t.Fatal("leave did not unbind textWindow and clear field before Preedit")
	}
	if s.textWindow != nil || s.field != "" || len(*ops) != 0 {
		t.Fatalf("leave left stale state or emitted ops: win=%v field=%q ops=%v", s.textWindow, s.field, *ops)
	}
}

func TestIMEEnterIgnoresClosedTargets(t *testing.T) {
	t.Run("targetAlreadyClosed", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 0)
		p, w, s, ops := newTestIMESeat(h)
		s.textWindow = nil
		w.closed = true
		w.textInput = &platform.TextInput{ID: "a", CaretH: 16}
		p.windows[w.surface] = w

		s.textInputEvent(0, []uintptr{w.surface})

		if s.textWindow != nil || s.field != "" || len(*ops) != 0 {
			t.Fatalf("enter bound closed window: win=%v field=%q ops=%v", s.textWindow, s.field, *ops)
		}
	})

	t.Run("targetClosedDuringPrevPreedit", func(t *testing.T) {
		prevH := newReentrantIMEHandler("hi", 0)
		p, prevW, s, ops := newTestIMESeat(prevH)
		prevW.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		*ops = nil

		nextH := newReentrantIMEHandler("next", 0)
		nextW := &window{
			p:         p,
			surface:   99,
			handler:   nextH,
			scale:     1,
			textInput: &platform.TextInput{ID: "a", CaretH: 16},
		}
		p.windows[nextW.surface] = nextW

		prevH.onPreedit = func() {
			nextW.closed = true
		}

		s.textInputEvent(0, []uintptr{nextW.surface})

		if s.textWindow != nil || s.field != "" || len(*ops) != 0 {
			t.Fatalf("enter bound window closed during prev Preedit: win=%v field=%q ops=%v", s.textWindow, s.field, *ops)
		}
	})

	t.Run("zeroProxySkipsBinding", func(t *testing.T) {
		h := newReentrantIMEHandler("hi", 0)
		_, w, s, ops := newTestIMESeat(h)
		w.textInput = &platform.TextInput{ID: "a", CaretH: 16}
		s.textInputProxy = 0

		s.textInputEvent(0, []uintptr{w.surface})

		if s.textWindow != nil || len(*ops) != 0 {
			t.Fatalf("enter with zero proxy bound window: win=%v ops=%v", s.textWindow, *ops)
		}
	})
}

func TestIMEApplyTextInputReentrancyGuards(t *testing.T) {
	t.Run("focusLostInTextStateSkipsReplaceText", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 1)
		h.doc.SelStart, h.doc.SelEnd = 1, 2
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		*ops = nil
		h.events = nil

		h.onTextState = func() { h.id = "other" }
		s.batch = textInputBatch{before: 1, after: 1, commit: "X"}
		s.applyTextInput(s.commits)

		if !slices.Equal(h.events, []string{`preedit "" 0`}) || len(*ops) != 0 {
			t.Fatalf("stale TextState still edited text or synced: events=%v ops=%v", h.events, *ops)
		}
	})

	t.Run("focusLostInTextLinesSkipsReplaceText", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 1)
		h.doc.SelStart, h.doc.SelEnd = 1, 2
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		*ops = nil
		h.events = nil

		textLinesCalls := 0
		h.onTextLines = func() {
			textLinesCalls++
			// Call 1/2 are from initial current() and post-Preedit current();
			// call 3 is inside selectionOffsets before ReplaceText.
			if textLinesCalls == 3 {
				w.closed = true
			}
		}
		s.batch = textInputBatch{before: 1, after: 1, commit: "X"}
		s.applyTextInput(s.commits)

		if !slices.Equal(h.events, []string{`preedit "" 0`}) || len(*ops) != 0 {
			t.Fatalf("stale selectionOffsets still edited text or synced: events=%v ops=%v", h.events, *ops)
		}
	})

	t.Run("reentrantSameFieldSetTextInputInPreeditNotClobberedByOldSnapshot", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 3)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{ID: "a", CaretX: 10, CaretY: 20, CaretH: 16})
		*ops = nil
		commitsBeforeBatch := s.commits

		reentered := false
		h.onPreedit = func() {
			// Fire only on the replacement preedit ("拼"), not the initial clear ("").
			if reentered || len(h.events) < 2 {
				return
			}
			reentered = true
			w.SetTextInput(&platform.TextInput{ID: "a", CaretX: 80, CaretY: 90, CaretH: 16})
		}

		s.batch = textInputBatch{preedit: "拼", caret: 3}
		s.applyTextInput(commitsBeforeBatch)

		if !reentered {
			t.Fatal("test did not trigger reentrant SetTextInput inside replacement Preedit")
		}
		// Only the reentrant SetTextInput commit should have occurred; the stale
		// snapshot from before Preedit must not overwrite s.sent.rect.
		if s.commits != commitsBeforeBatch+1 {
			t.Fatalf("commits = %d, want %d (stale snapshot sent extra commit, ops=%v)", s.commits, commitsBeforeBatch+1, *ops)
		}
		wantRect := [4]int32{80, 90, 1, 16}
		if s.sent.rect != wantRect {
			t.Fatalf("sent.rect = %v, want %v", s.sent.rect, wantRect)
		}
	})

	t.Run("reentrantSameFieldSetTextInputInTextSnapshotSkipsStaleSend", func(t *testing.T) {
		h := newReentrantIMEHandler("abc", 3)
		_, w, s, ops := newTestIMESeat(h)
		w.SetTextInput(&platform.TextInput{ID: "a", CaretX: 10, CaretY: 20, CaretH: 16})
		*ops = nil
		commitsBeforeBatch := s.commits

		reentered := false
		h.onTextState = func() {
			if reentered {
				return
			}
			reentered = true
			w.SetTextInput(&platform.TextInput{ID: "a", CaretX: 60, CaretY: 70, CaretH: 16})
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

type hideFocusIMEHandler struct {
	*reentrantIMEHandler
	w *window
}

// TextInputFocused mirrors ui.platformHandler.TextInputFocused, which returns
// false whenever the window is closed or hidden.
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
		w.SetTextInput(&platform.TextInput{ID: "a", CaretH: 16})
		calls = nil
		base.events = nil
		return w, s, base, &calls
	}

	t.Run("preeditReentrantSetTextInputDoesNotReenable", func(t *testing.T) {
		w, s, h, calls := newHideFixture(t)
		var sawHiddenInPreedit bool
		h.onPreedit = func() {
			sawHiddenInPreedit = w.hidden
			w.SetTextInput(&platform.TextInput{ID: "reenter", CaretH: 16})
		}

		w.hideSurface()

		if !sawHiddenInPreedit {
			t.Fatal("w.hidden was false during hideSurface Preedit callback")
		}
		if !slices.Equal(h.events, []string{`preedit "" 0`}) {
			t.Fatalf("events = %v, want single final preedit clear", h.events)
		}
		// Seat keeps textWindow bound in case unmapDeferred is later canceled,
		// while field is cleared and no enable (op 1) was sent on textInputProxy.
		if s.textWindow != w || s.field != "" {
			t.Fatalf("post-hide seat state: textWindow=%v field=%q", s.textWindow, s.field)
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
		// HoldDestroy keeps w.surface non-zero across Close() so performUnmap
		// would emit wl_surface.attach(0)/commit if hideSurface failed to recheck w.closed.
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
